// Package methodset distinguishes methods that are callable without type arguments.
package methodset

import "go/types"

// Generic reports whether the method declares its own type parameters.
// A generic receiver alone does not make a method generic.
func Generic(s *types.Selection) bool {
	m, ok := s.Obj().(*types.Func)
	return ok && m.Signature().TypeParams().Len() != 0
}

// Lookup returns an exported method usable at runtime.
func Lookup(set *types.MethodSet, name string) *types.Selection {
	s := set.Lookup(nil, name)
	if s != nil && Generic(s) {
		return nil
	}
	return s
}

// Any reports whether a type has at least one runtime method.
func Any(typ types.Type) bool {
	set := types.NewMethodSet(typ)
	for i := range set.Len() {
		if !Generic(set.At(i)) {
			return true
		}
	}
	return false
}
