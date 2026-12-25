package typegraph

import "go/types"

// HasLocalScope reports whether identifying t requires a declaration
// outside package scope. A named type depends on its type arguments,
// not on the declarations in its underlying representation.
func HasLocalScope(t types.Type) bool {
	return make(scopeWalk).local(t)
}

type scopeWalk map[types.Type]bool

func (seen scopeWalk) local(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	switch v := t.(type) {
	case *types.Named:
		o := v.Origin().Obj()
		if o.Pkg() != nil && o.Parent() != o.Pkg().Scope() {
			return true
		}
		for a := range v.TypeArgs().Types() {
			if seen.local(a) {
				return true
			}
		}
	case *types.Map:
		return seen.local(v.Key()) || seen.local(v.Elem())
	case interface{ Elem() types.Type }:
		return seen.local(v.Elem())
	case *types.Struct:
		for f := range v.Fields() {
			if seen.local(f.Type()) {
				return true
			}
		}
	case *types.Tuple:
		for a := range v.Variables() {
			if seen.local(a.Type()) {
				return true
			}
		}
	case *types.Signature:
		if r := v.Recv(); r != nil && seen.local(r.Type()) {
			return true
		}
		return seen.local(v.Params()) || seen.local(v.Results())
	case *types.Interface:
		for i := range v.NumEmbeddeds() {
			if seen.local(v.EmbeddedType(i)) {
				return true
			}
		}
		for i := range v.NumExplicitMethods() {
			if seen.local(v.ExplicitMethod(i).Type()) {
				return true
			}
		}
	}
	return false
}
