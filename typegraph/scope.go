package typegraph

import (
	"go/types"
	"iter"
)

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
		return seen.any(v.TypeArgs().Types())
	case *types.Map:
		return seen.local(v.Key()) || seen.local(v.Elem())
	case interface{ Elem() types.Type }:
		return seen.local(v.Elem())
	case *types.Struct:
		return localObjects(seen, v.Fields())
	case *types.Tuple:
		return localObjects(seen, v.Variables())
	case *types.Signature:
		r := v.Recv()
		return r != nil && seen.local(r.Type()) || seen.local(v.Params()) || seen.local(v.Results())
	case *types.Interface:
		return seen.any(v.EmbeddedTypes()) || localObjects(seen, v.ExplicitMethods())
	}
	return false
}

func (seen scopeWalk) any(ts iter.Seq[types.Type]) bool {
	for t := range ts {
		if seen.local(t) {
			return true
		}
	}
	return false
}

func localObjects[T types.Object](seen scopeWalk, objects iter.Seq[T]) bool {
	for obj := range objects {
		if seen.local(obj.Type()) {
			return true
		}
	}
	return false
}
