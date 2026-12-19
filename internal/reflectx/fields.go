// Package reflectx resolves Go struct fields, access rights and type relations
// without depending on a compiler or interpreter value representation.
package reflectx

import (
	"reflect"
	"slices"
)

// Field keeps the actual type alongside its Go layout. A script type
// need not have a corresponding native reflect.Type.
type Field[T comparable] struct {
	reflect.StructField
	View T
}

// Fields reads declarations by index, avoiding a copy of the field table
// when a native type is embedded in a script type.
type Fields[T comparable] struct {
	// Struct follows an embedded pointer and reports the type and its
	// field count. A negative count denotes a non-struct.
	Struct func(T) (T, int)
	Field  func(T, int) Field[T]
}

// ByIndex returns the field as declared on its immediate parent.
// An empty path selects the root struct itself.
func (fields Fields[T]) ByIndex(t T, path []int) Field[T] {
	f := Field[T]{View: t}
	for j, i := range path {
		if j != 0 {
			t, _ = fields.Struct(f.View)
		}
		f = fields.Field(t, i)
	}
	if len(path) > 0 && f.Index == nil {
		f.Index = []int{path[len(path)-1]}
	}
	return f
}

type Access uint8

const (
	Public Access = iota
	embedded
	private
)

// A private embedded field can promote public fields. A private named
// field keeps its entire subtree read-only.
func (a Access) Field(f reflect.StructField) Access {
	switch {
	case a == private:
		return private
	case f.IsExported():
		return Public
	case f.Anonymous:
		return embedded
	default:
		return private
	}
}

// Indexing and interface extraction lose the embedding path.
func (a Access) Inherited() Access {
	if a == Public {
		return Public
	}
	return private
}

func descend(index []int, i int) []int {
	return append(index[:len(index):len(index)], i)
}

// Lookup stops at the first matching depth. Multiple paths to one type
// contribute separate matches, even though we only visit it once.
func (fields Fields[T]) Lookup(root T, name string) (Field[T], bool) {
	type path struct {
		count     int
		index     []int
		ambiguous bool
	}
	t, n := fields.Struct(root)
	seen := map[T]bool{}
	level := map[T]path{t: {count: n}}
	for len(level) > 0 {
		next := map[T]path{}
		var match Field[T]
		for typ, p := range level {
			if seen[typ] {
				continue
			}
			seen[typ] = true
			for i := range p.count {
				f := fields.Field(typ, i)
				if f.Name == name {
					if p.ambiguous || match.Index != nil {
						return Field[T]{}, false
					}
					f.Index = descend(p.index, i)
					match = f
				} else if f.Anonymous {
					child, count := fields.Struct(f.View)
					if count <= 0 || seen[child] {
						continue
					}
					_, duplicate := next[child]
					next[child] = path{count, descend(p.index, i), duplicate || p.ambiguous}
				}
			}
		}
		if match.Index != nil {
			return match, true
		}
		level = next
	}
	return Field[T]{}, false
}

// Visible follows declaration order. A shallower match displaces a
// deeper one, and a tie hides both. Only cut cycles on the active path.
func (fields Fields[T]) Visible(root T) []Field[T] {
	var out []Field[T]
	byName := make(map[string]int)
	active := make(map[T]bool)
	var walk func(T, []int)
	walk = func(t T, path []int) {
		t, n := fields.Struct(t)
		if n <= 0 || active[t] {
			return
		}
		active[t] = true
		for j := range n {
			f := fields.Field(t, j)
			f.Index = descend(path, j)
			keep := true
			if idx, ok := byName[f.Name]; ok {
				old := &out[idx]
				if len(old.Index) >= len(f.Index) {
					old.Name = ""
				}
				keep = len(old.Index) > len(f.Index)
			}
			if keep {
				byName[f.Name] = len(out)
				out = append(out, f)
			}
			if f.Anonymous {
				walk(f.View, f.Index)
			}
		}
		delete(active, t)
	}
	walk(root, nil)
	return slices.DeleteFunc(out, func(f Field[T]) bool { return f.Name == "" })
}
