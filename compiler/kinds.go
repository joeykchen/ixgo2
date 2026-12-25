package compiler

import (
	"go/token"
	"go/types"
	"math"
	"strconv"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// The basic kinds shared by native maps and channels are a strict
// subset of the scalar kinds understood by the interpreter.
func scalarKind(t types.Type) engine.Kind {
	if b, ok := t.Underlying().(*types.Basic); ok {
		if k := basicKinds[b.Kind()]; k >= engine.Integer && k <= engine.Text {
			return k
		}
	}
	return engine.Void
}

var basicKinds = [...]engine.Kind{
	types.Bool: engine.Boolean, types.String: engine.Text, types.Int: engine.Integer,
	types.Int8: engine.Int8Kind, types.Int16: engine.Int16Kind, types.Int32: engine.RuneKind, types.Int64: engine.Int64Kind,
	types.Uint: engine.UintKind, types.Uint8: engine.ByteKind, types.Uint16: engine.Uint16Kind, types.Uint32: engine.Uint32Kind, types.Uint64: engine.Uint64Kind, types.Uintptr: engine.UintptrKind,
	types.Float32: engine.Float32Kind, types.Float64: engine.Floating,
	types.Complex64: engine.Complex64Kind, types.Complex128: engine.Complex128Kind,
	types.UnsafePointer: engine.OpaqueKind, types.UntypedNil: engine.UntypedNil,
}

// kind validates a Go type and selects its VM storage. Container helpers
// return Void for unsupported layouts so the diagnostic names the Go type.
func (c *compiler) kind(t types.Type, pos token.Pos) engine.Kind {
	var k engine.Kind
	if t != nil {
		switch u := types.Default(t).Underlying().(type) {
		case *types.Basic:
			k = basicKinds[u.Kind()]
			if strconv.IntSize < 64 && (k == engine.Int64Kind || k == engine.Uint64Kind) {
				c.fail(pos, "unsupported %v on 32-bit host", t)
			}
		case *types.Pointer:
			k = c.referenceKind(u.Elem(), pos, engine.PointerKind)
		case *types.Interface:
			switch {
			case u.Empty():
				k = engine.AnyKind
			case types.Identical(t, types.Universe.Lookup("error").Type()):
				k = engine.ErrorKind
			case u.IsMethodSet():
				k = engine.InterfaceKind
			}
		case *types.Array:
			k = c.arrayKind(u, pos)
		case *types.Chan:
			k = c.channelKind(u, pos)
		case *types.Map:
			k = c.mapKind(u, pos)
		case *types.Slice:
			k = c.sliceKind(u.Elem(), pos)
		case *types.Signature:
			if u.Variadic() {
				// An indirect call needs the same supported final slice
				// type as a declaration, even if the function is nil.
				c.kind(u.Params().At(u.Params().Len()-1).Type(), pos)
			}
			k = engine.Callable
		case *types.Struct:
			if u == reflectAPI.value.Underlying() {
				return engine.ReflectValueKind
			}
			c.recordShape(u, pos)
			k = engine.Structure
		}
	}
	if k == engine.Void {
		c.fail(pos, "unsupported type %v", t)
	}
	return k
}

// Reference edges can return to the same map or record. Visit each
// target once without retaining go/types objects in the finished program.
func (c *compiler) referenceKind(t types.Type, pos token.Pos, k engine.Kind) engine.Kind {
	if c.references[t] {
		return k
	}
	if c.references == nil {
		c.references = make(map[types.Type]bool)
	}
	c.references[t] = true
	c.kind(t, pos)
	return k
}

// Named elements retain script identity, even if their storage is empty.
func isEmptyStruct(t types.Type) bool {
	s, ok := types.Unalias(t).(*types.Struct)
	return ok && s.NumFields() == 0
}

func (c *compiler) arrayKind(a *types.Array, pos token.Pos) engine.Kind {
	if a.Len() > engine.ArrayLimit(types.Identical(a.Elem(), types.Typ[types.Byte])) {
		c.fail(pos, "array length exceeds element limit")
	}
	elem := c.arrayElement(a.Elem(), pos)
	if elem == engine.Void {
		return engine.Void
	}
	if elem.ShapedElement() && a.Len() > int64(c.elementShape(pos, a).MaxElements()) {
		c.fail(pos, "record array exceeds slot limit")
	}
	return engine.ArrayOf(elem, a.Len())
}

func (c *compiler) arrayElement(t types.Type, pos token.Pos) engine.Kind {
	switch t.Underlying().(type) {
	case *types.Array:
		return engine.ArrayKind
	case *types.Slice, *types.Map, *types.Chan:
		return c.referenceKind(t, pos, engine.ReferenceKind)
	}
	if isEmptyStruct(t) {
		return engine.EmptyRecord
	}
	if k := c.kind(t, pos); k.ArrayOps() != nil {
		return k
	}
	return engine.Void
}

// Slices use the array element table, including pointer cells, named
// records and empty structs. A recursive slice edge needs a finite check.
func (c *compiler) sliceKind(elem types.Type, pos token.Pos) engine.Kind {
	switch u := elem.Underlying().(type) {
	case *types.Struct:
		if u == reflectAPI.value.Underlying() {
			return engine.ReferenceSlice
		}
	case *types.Signature:
		// A variadic function may take a slice of its own type.
		return engine.FunctionSlice
	case *types.Array:
		return c.referenceKind(elem, pos, engine.ArraySlice)
	}
	if a := c.arrayElement(elem, pos).ArrayOps(); a != nil {
		return a.Slice
	}
	return engine.Void
}

func (c *compiler) mapKind(m *types.Map, pos token.Pos) engine.Kind {
	key := c.kind(m.Key(), pos)
	if key.IsArray() {
		key = engine.ArrayKind
	}
	if !key.IsScalar() && !key.BoxedKey() {
		return engine.Void
	}
	var elem engine.Kind
	switch m.Elem().Underlying().(type) {
	case *types.Map, *types.Signature, *types.Chan, *types.Array:
		// A recursive map has no finite expansion. The descriptor retains
		// the precise type while the entry keeps the entire reference.
		elem = c.referenceKind(m.Elem(), pos, engine.ReferenceKind)
	default:
		elem = c.kind(m.Elem(), pos)
		switch elem {
		case engine.Structure:
			if isEmptyStruct(m.Elem()) {
				elem = engine.EmptyRecord
			}
		case engine.OpaqueKind, engine.ReflectValueKind:
			return engine.Void
		}
	}
	return key<<8 | elem
}

// Only records and arrays need storage beyond an empty slot. A scalar
// array has a kind but no element shape. reflect.Value stays opaque.
func (c *compiler) aggregateLayout(pos token.Pos, typ types.Type) (engine.Kind, *engine.RecordShape) {
	switch u := typ.Underlying().(type) {
	case *types.Struct:
		if u != reflectAPI.value.Underlying() {
			return engine.Structure, c.recordShape(u, pos)
		}
	case *types.Array:
		k := c.kind(u, pos)
		return k, c.aggregateShape(pos, u, k)
	}
	return engine.Void, nil
}

func (c *compiler) aggregateShape(pos token.Pos, t types.Type, k engine.Kind) *engine.RecordShape {
	if k == engine.Structure {
		return c.recordShape(t.Underlying(), pos)
	}
	if k.RecordArray() {
		return c.elementShape(pos, t)
	}
	return nil
}

func (c *compiler) elementShape(pos token.Pos, t types.Type) *engine.RecordShape {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	elem := t.Underlying().(interface{ Elem() types.Type }).Elem()
	return c.recordShape(elem.Underlying(), pos)
}

// Cache the zero value by Go type before following pointer fields. The
// immutable template contains no go/types objects and can be shared by instances.
func (c *compiler) recordShape(t types.Type, pos token.Pos) *engine.RecordShape {
	if shape := c.recordShapes[t]; shape != nil {
		return shape
	}
	// A nested array has one array field in the layout. Its runtime
	// representation stays a plain array, with no wrapper per element.
	width := 1
	st, _ := t.(*types.Struct)
	if st != nil {
		width = st.NumFields()
	}
	if width >= math.MaxUint16 {
		c.fail(pos, "too many fields")
	}
	if c.recordShapes == nil {
		c.recordShapes = make(map[types.Type]*engine.RecordShape)
	}
	shape := &engine.RecordShape{Zero: make(engine.Fields, width), Slots: width}
	c.recordShapes[t] = shape
	for i := range width {
		typ := t
		if st != nil {
			typ = st.Field(i).Type()
		}
		k := c.kind(typ, pos)
		switch {
		case k == engine.Structure:
			child := c.recordShapes[typ.Underlying()]
			shape.Slots += child.Slots
			shape.Zero[i].X = child.Zero
		case k.IsArray():
			elem := c.aggregateShape(pos, typ, k)
			shape.Slots += elem.ArraySlots(k.ArrayLen())
			if shape.Slots <= engine.MaxSlots {
				shape.Zero[i] = k.ZeroSlot(elem)
			}
		}
		if shape.Slots > engine.MaxSlots {
			c.fail(pos, "record size exceeds slot limit")
		}
	}
	return shape
}
