package typegraph

import (
	"go/types"

	"github.com/joeykchen/ixgo2/internal/typekey"
	"golang.org/x/tools/go/types/typeutil"
)

type encoder struct {
	instances typeutil.Map
	Table
	refs     map[types.Type]int
	packages map[string]int
	depth    int
}

// Encode keeps the input order, removes aliases and represents each
// instantiated declaration as a concrete named type with concrete methods.
func Encode(ts ...types.Type) (table Table, err error) {
	defer catch(&err)
	e := encoder{refs: make(map[types.Type]int), packages: make(map[string]int)}
	e.Roots = make([]int, len(ts))
	for j, t := range ts {
		if t != nil {
			e.Roots[j] = e.add(t)
		}
	}
	e.validate()
	return e.Table, nil
}

func (e *encoder) pkg(p *types.Package) int {
	if p == nil {
		return 0
	}
	if i := e.packages[p.Path()]; i != 0 {
		if e.Packages[i-1].Name != p.Name() {
			reject("inconsistent package %q", p.Path())
		}
		return i
	}
	e.Packages = append(e.Packages, pkg{Path: p.Path(), Name: p.Name()})
	e.packages[p.Path()] = len(e.Packages)
	return len(e.Packages)
}

func (e *encoder) variable(v *types.Var) field {
	return field{Name: v.Name(), Package: e.pkg(v.Pkg()), Type: e.add(v.Type())}
}

func (e *encoder) tuple(t *types.Tuple) []field {
	var out []field
	for v := range t.Variables() {
		out = append(out, e.variable(v))
	}
	return out
}

func (e *encoder) structFields(t *types.Struct) []field {
	fields := make([]field, t.NumFields())
	for i := range t.NumFields() {
		v := t.Field(i)
		fields[i] = e.variable(v)
		fields[i].Tag = t.Tag(i)
		fields[i].Embedded = v.Embedded()
	}
	return fields
}

func (e *encoder) methods(n int, method func(int) *types.Func) []field {
	out := make([]field, n)
	for i := range n {
		m := method(i)
		sig := m.Signature()
		// Only an anonymous interface needs its receiver wired up after decoding.
		if recv := sig.Recv(); recv != nil {
			if _, anon := types.Unalias(recv.Type()).(*types.Interface); anon {
				sig = withoutReceiver(sig)
			}
		}
		out[i] = field{Name: m.Name(), Package: e.pkg(m.Pkg()), Type: e.add(sig)}
	}
	return out
}

// An instantiated interface and its receiver must use the same
// declaration even when separate type checkers created them.
func (e *encoder) instanceRef(typ types.Type) int {
	switch t := typ.(type) {
	case *types.Named:
		if t.TypeArgs().Len() != 0 {
			if prior := e.instances.At(t); prior != nil {
				return e.refs[prior.(*types.Named)]
			}
			e.instances.Set(t, t)
		}
	case *types.Interface:
		if t.NumExplicitMethods() == 0 {
			return 0
		}
		recv := t.ExplicitMethod(0).Signature().Recv()
		if n, ok := types.Unalias(recv.Type()).(*types.Named); ok && n.TypeArgs().Len() != 0 {
			if prior := e.instances.At(n); prior != nil {
				return e.refs[prior.(*types.Named).Underlying()]
			}
		}
	}
	return 0
}

func (e *encoder) add(typ types.Type) int {
	if typ == nil {
		reject("missing component type")
	}
	typ = types.Unalias(typ)
	if ref := e.refs[typ]; ref != 0 {
		return ref
	}
	if ref := e.instanceRef(typ); ref != 0 {
		return ref
	}
	id := len(e.Nodes) + 1
	e.depth++
	if e.depth > maxDepth {
		reject("type nesting too deep")
	}
	e.refs[typ] = id
	e.Nodes = append(e.Nodes, node{})
	// Recursive calls can reallocate Nodes. Resolve the value before
	// indexing the slice again.
	n := e.describe(typ)
	e.Nodes[id-1] = n
	e.depth--
	return id
}

func (e *encoder) describe(typ types.Type) node {
	var n node
	switch t := typ.(type) {
	case *types.Basic:
		n.Kind, n.Basic = "basic", int(t.Kind())
	case *types.Pointer:
		n.Kind, n.Elem = "pointer", e.add(t.Elem())
	case *types.Slice:
		n.Kind, n.Elem = "slice", e.add(t.Elem())
	case *types.Array:
		n.Kind, n.Elem, n.Length = "array", e.add(t.Elem()), t.Len()
	case *types.Map:
		n.Kind, n.Key, n.Elem = "map", e.add(t.Key()), e.add(t.Elem())
	case *types.Chan:
		n.Kind, n.Direction, n.Elem = "chan", int(t.Dir()), e.add(t.Elem())
	case *types.Struct:
		n.Kind = "struct"
		n.Fields = e.structFields(t)
	case *types.Tuple:
		n.Kind, n.Fields = "tuple", e.tuple(t)
	case *types.Signature:
		if t.TypeParams().Len() != 0 {
			reject("generic signature")
		}
		n.Kind, n.Variadic = "signature", t.Variadic()
		if r := t.Recv(); r != nil {
			v := e.variable(r)
			if types.IsInterface(r.Type()) {
				n.InterfaceReceiver = &v
			} else {
				n.Receiver = &v
			}
		}
		n.Fields, n.Results = e.tuple(t.Params()), e.tuple(t.Results())
	case *types.Named:
		if t == types.Universe.Lookup("error").Type() {
			n.Kind = "error"
			break
		}
		if t.TypeParams().Len() != t.TypeArgs().Len() {
			reject("open generic %s", t.Obj().Name())
		}
		obj := t.Obj()
		n.Kind, n.Name, n.Package = "named", obj.Name(), e.pkg(obj.Pkg())
		// Concrete instances with local arguments need separate scopes:
		// same-spelled arguments may refer to different declarations.
		n.Local = HasLocalScope(t)
		if !n.Local && t.TypeArgs().Len() != 0 {
			n.Name = typekey.ConcreteName(t)
		}
		n.Elem = e.add(t.Underlying())
		n.Methods = e.methods(t.NumMethods(), t.Method)
	case *types.Interface:
		if !t.IsMethodSet() {
			reject("constraint interface")
		}
		n.Kind, n.Implicit = "interface", t.IsImplicit()
		n.Methods = e.methods(t.NumExplicitMethods(), t.ExplicitMethod)
		for i := range t.NumEmbeddeds() {
			n.Embedded = append(n.Embedded, e.add(t.EmbeddedType(i)))
		}
	default:
		reject("unsupported type %T", typ)
	}
	checkNodeShape(&n)
	return n
}

func withoutReceiver(sig *types.Signature) *types.Signature {
	return types.NewSignatureType(nil, nil, nil, sig.Params(), sig.Results(), sig.Variadic())
}

// The recursive walk stops on the first unsupported or malformed type.
const maxDepth = 512
