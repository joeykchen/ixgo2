package reflectx

// Identical compares declared fields in order. A conversion may ignore
// tags. The caller compares the field types, including nested named types.
func (fields Fields[T]) Identical(a, b T, ignoreTags bool, same func(T, T) bool) bool {
	a, n := fields.Struct(a)
	b, m := fields.Struct(b)
	if n < 0 || n != m {
		return false
	}
	for i := range n {
		f, g := fields.Field(a, i), fields.Field(b, i)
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
