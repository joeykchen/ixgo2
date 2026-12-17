package main

import (
	"fmt"
	"go/types"
	"strings"
)

// A static slot has one script spelling and one Value constructor.
// Package functions, callbacks, object methods and proxy methods all
// resolve types here before choosing a frame or Value operation.
type slotType struct {
	name, box string
	args      string // type arguments for a container helper
	basic     *types.Basic
}

func describeSlot(t types.Type) slotType {
	switch v := types.Unalias(t).(type) {
	case *types.Basic:
		name := scalarName(v)
		if name != "" {
			box := strings.ToUpper(name[:1]) + name[1:]
			if v.Kind() == types.Float64 {
				box = "Float"
			}
			return slotType{name: name, box: box, basic: v}
		}
	case *types.Slice:
		return describeSlot(v.Elem()).slice()
	case *types.Array:
		if e := describeSlot(v.Elem()); e.sequenceElement() {
			return slotType{name: fmt.Sprintf("[%d]%s", v.Len(), e.name), box: "ArrayValue", args: e.name}
		}
	case *types.Map:
		if k, e := mapScalar(v.Key()), mapElem(v.Elem()); k != "" && e != "" {
			return slotType{name: "map[" + k + "]" + e, box: "MapValue", args: k + "," + e}
		}
	default:
		if types.Identical(t, types.Universe.Lookup("any").Type()) {
			return slotType{name: "any", box: "Any"}
		}
		if types.Identical(t, types.Universe.Lookup("error").Type()) {
			return slotType{name: "error", box: "Error"}
		}
	}
	return slotType{}
}

// Frame access widens numeric values into three register classes. The
// exact scalar spelling is still required for conversions at the Go call.
func (s slotType) frame() (method, store string) {
	b := s.basic
	if b == nil {
		return s.box, ""
	}
	switch {
	case b.Info()&types.IsInteger != 0:
		method, store = "Int", "int"
	case b.Info()&types.IsFloat != 0:
		method, store = "Float64", "float64"
	case b.Info()&types.IsComplex != 0:
		method, store = "Complex128", "complex128"
	default:
		return s.box, ""
	}
	if b.Name() == store {
		return method, ""
	}
	return method, store
}

func (s slotType) read(i int) string {
	switch s.box {
	case "MapValue":
		return fmt.Sprintf("ixgo2.HostMap[%s](f,%d)", s.args, i)
	case "ArrayValue", "SliceValue":
		src := fmt.Sprintf("ixgo2.HostSlice[%s](f,%d)", s.args, i)
		if s.box == "ArrayValue" {
			return s.name + "(" + src + ")"
		}
		return src
	}
	method, store := s.frame()
	src := fmt.Sprintf("f.%s(%d)", method, i)
	if store != "" {
		return s.basic.Name() + "(" + src + ")"
	}
	return src
}

// Store results only after reading all inputs. The VM may reuse their slots.
func (s slotType) write(i int) string {
	return s.writeValue(i, fmt.Sprintf("r%d", i))
}

func (s slotType) writeValue(i int, arg string) string {
	switch s.box {
	case "MapValue":
		return fmt.Sprintf("ixgo2.SetHostMap(f,%d,%s)", i, arg)
	case "ArrayValue":
		arg += "[:]"
		fallthrough
	case "SliceValue":
		return fmt.Sprintf("ixgo2.SetHostSlice(f,%d,%s)", i, arg)
	}
	method, store := s.frame()
	if store != "" {
		arg = store + "(" + arg + ")"
	}
	return fmt.Sprintf("f.Set%s(%d,%s)", method, i, arg)
}

// Values returned by callbacks and arguments passed to proxies use the
// same public accessors. MapFromValue preserves shared map storage.
func (s slotType) unbox(src string) string {
	switch s.box {
	case "String":
		return src + ".Text()"
	case "Any":
		return src + ".Interface()"
	case "SliceValue", "ArrayValue":
		return src + ".Interface().(" + s.name + ")"
	case "MapValue":
		return "ixgo2.MapFromValue[" + s.args + "](" + src + ")"
	}
	return src + "." + s.box + "()"
}

func scalarName(b *types.Basic) string {
	if b.Info()&(types.IsBoolean|types.IsNumeric|types.IsString) == 0 {
		return ""
	}
	switch b.Kind() {
	case types.Uint8:
		return "byte"
	case types.Int32:
		return "rune"
	}
	return b.Name()
}

func (s slotType) sequenceElement() bool {
	return s.basic != nil && s.basic.Info()&types.IsComplex == 0
}

func (s slotType) slice() slotType {
	if !s.sequenceElement() && s.box != "Any" {
		return slotType{}
	}
	return slotType{name: "[]" + s.name, box: "SliceValue", args: s.name}
}

func mapElem(t types.Type) string {
	if types.Identical(t, types.Universe.Lookup("any").Type()) {
		return "any"
	}
	return mapScalar(t)
}

func mapScalar(t types.Type) string {
	if b, ok := types.Unalias(t).(*types.Basic); ok {
		switch b.Kind() {
		case types.Int, types.String, types.Float64, types.Bool:
			return b.Name()
		}
	}
	return ""
}

// Resolve the Go type and its script slot together so parameter, result
// and callback conversions all use the host's chosen scalar width.
func (o *groupEmitter) resolve(t types.Type) (types.Type, slotType) {
	b, ok := t.Underlying().(*types.Basic)
	if o.pkg == nil || !ok {
		return t, describeSlot(t)
	}
	t = o.localScalar(t)
	if name := o.group.Scalars[types.TypeString(t, types.RelativeTo(o.pkg))]; name != "" {
		// emitScalars has checked the mapping and its numeric category.
		b = types.Unalias(types.Universe.Lookup(name).Type()).(*types.Basic)
	} else if o.g != nil {
		if mapped, ok := o.g.scalars[types.Unalias(t)]; ok {
			b = mapped.basic
		}
	}
	return t, describeSlot(b)
}

func (s slotType) converts(t types.Type) bool {
	return s.basic != nil && !types.Identical(t, s.basic)
}

// Methods, callbacks and slices must agree on how to name a converted
// scalar. Discovery must not add imports for a signature it might skip.
func (o *groupEmitter) nativeScalar(t types.Type) (*types.Package, string) {
	if name := describeSlot(t).name; name != "" {
		return nil, name
	}
	local := types.TypeString(t, types.RelativeTo(o.pkg))
	if obj, ok := o.pkg.Scope().Lookup(local).(*types.TypeName); ok && obj.Exported() {
		return o.pkg, local
	}
	mapped := o.g.scalars[types.Unalias(t)]
	return mapped.pkg, mapped.name
}

func (o *groupEmitter) scalarConversion(t types.Type) string {
	pkg, name := o.nativeScalar(t)
	if pkg == nil {
		return name
	}
	return o.g.importAlias(pkg) + "." + name
}

// A promoted method may spell a public scalar using its defining package's
// alias. Prefer the local spelling supplied by the host for that named type.
func (o *groupEmitter) localScalar(t types.Type) types.Type {
	typ, named := types.Unalias(t).(*types.Named)
	if !named || typ.Obj().Pkg() == o.pkg {
		return t
	}
	if alias, ok := t.(*types.Alias); ok && alias.Obj().Pkg() == o.pkg {
		return t
	}
	if o.aliases == nil {
		o.aliases = make(map[types.Type]types.Type)
		for _, name := range o.pkg.Scope().Names() {
			obj, ok := o.pkg.Scope().Lookup(name).(*types.TypeName)
			if !ok || !obj.IsAlias() || !obj.Exported() {
				continue
			}
			key := types.Unalias(obj.Type())
			if o.aliases[key] == nil || o.group.Scalars[name] != "" {
				o.aliases[key] = obj.Type()
			}
		}
	}
	if alias := o.aliases[typ]; alias != nil {
		return alias
	}
	return t
}

// A type entry preserves its Go identity across data conversions. It grants
// no methods. Match the scalar and flat record layouts accepted by the VM.
func dataType(t types.Type) bool {
	n, ok := t.(*types.Named)
	if !ok || n.TypeParams().Len() != 0 {
		return false
	}
	if row, ok := n.Underlying().(*types.Struct); ok {
		for f := range row.Fields() {
			if !f.Exported() || f.Embedded() || describeSlot(f.Type()).basic == nil {
				return false
			}
		}
		return true
	}
	return describeSlot(n.Underlying()).basic != nil
}
