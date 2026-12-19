package reflectx

// IdenticalFields compares declared fields in order. A conversion may ignore
// tags. The caller compares the field types, including nested named types.
func IdenticalFields(a, b Type, ignoreTags bool, same func(Type, Type) bool) bool {
	a, n := embeddedStruct(a)
	b, m := embeddedStruct(b)
	if n < 0 || n != m {
		return false
	}
	for i := range n {
		f, g := FieldAt(a, i), FieldAt(b, i)
		if f.Name != g.Name || f.PkgPath != g.PkgPath || f.Anonymous != g.Anonymous ||
			!ignoreTags && f.Tag != g.Tag || !same(f.View, g.View) {
			return false
		}
	}
	return true
}

// Implements checks the static method set. Each key includes the signature
// and, for private methods, the package identity.
func Implements[K comparable, V any](have, need map[K]V) bool {
	if len(have) < len(need) {
		return false
	}
	for key := range need {
		if _, ok := have[key]; !ok {
			return false
		}
	}
	return true
}
