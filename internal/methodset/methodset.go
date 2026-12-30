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

// Receiver defers building a method set when a declaration proves it is nonempty.
type Receiver struct {
	typ types.Type
	set *types.MethodSet
}

// For returns a receiver if typ has a method callable without type arguments.
func For(typ types.Type) (Receiver, bool) {
	base := types.Unalias(typ)
	p, pointer := base.(*types.Pointer)
	if pointer {
		base = types.Unalias(p.Elem())
	}
	// A declared value method belongs to T and *T. Pointer methods only
	// prove that *T has methods. The origin suffices for both checks.
	if n, ok := base.(*types.Named); ok && !types.IsInterface(n) {
		for m := range n.Origin().Methods() {
			sig := m.Signature()
			_, needsPointer := types.Unalias(sig.Recv().Type()).(*types.Pointer)
			if (pointer || !needsPointer) && sig.TypeParams().Len() == 0 {
				return Receiver{typ: typ}, true
			}
		}
	}
	set := types.NewMethodSet(typ)
	for s := range set.Methods() {
		if !Generic(s) {
			return Receiver{set: set}, true
		}
	}
	return Receiver{}, false
}

// Lookup resolves a single request by name. For repeated lookups, build the
// set once so we never walk the embedding graph for every interface method.
func (r *Receiver) Lookup(m *types.Func, requests int) (types.Selection, bool) {
	if r.set == nil {
		if requests == 1 {
			s, ok := types.LookupSelection(r.typ, false, m.Pkg(), m.Name())
			return s, ok && s.Kind() == types.MethodVal
		}
		r.set = types.NewMethodSet(r.typ)
	}
	if s := r.set.Lookup(m.Pkg(), m.Name()); s != nil {
		return *s, true
	}
	return types.Selection{}, false
}

// Any reports whether a type has at least one runtime method.
func Any(typ types.Type) bool {
	_, ok := For(typ)
	return ok
}
