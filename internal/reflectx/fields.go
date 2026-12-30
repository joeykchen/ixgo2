// Package reflectx resolves Go struct fields, access rights and type relations
// without depending on a compiler or interpreter value representation.
package reflectx

import (
	"reflect"
	"slices"
)

// Field keeps the actual type alongside its Go layout. A script type
// need not have a corresponding native reflect.Type.
type Field struct {
	reflect.StructField
	View Type
}

func nativeField(f reflect.StructField) Field {
	return Field{StructField: f, View: f.Type}
}

func fieldCount(t Type) (int, bool) {
	switch v := t.(type) {
	case reflect.Type:
		if v.Kind() == reflect.Struct {
			return v.NumField(), true
		}
	case *ScriptType:
		if v.Fields != nil {
			return len(v.Fields), true
		}
	}
	return 0, false
}

func NumField(t Type) int {
	if n, ok := fieldCount(t); ok {
		return n
	}
	panic("reflect: NumField of non-struct type " + t.String())
}

func fieldAt(t Type, i int) (Field, bool) {
	n, ok := fieldCount(t)
	if !ok || i < 0 || i >= n {
		return Field{}, false
	}
	switch x := t.(type) {
	case *ScriptType:
		return x.Fields[i], true
	case reflect.Type:
		return nativeField(x.Field(i)), true
	}
	return Field{}, false
}

// FieldType looks up a struct field in a script or native type by index.
func FieldType(t Type, i int) (Type, bool) {
	if f, ok := fieldAt(t, i); ok {
		return f.View, true
	}
	return nil, false
}

func FieldAt(t Type, i int) Field {
	if f, ok := fieldAt(t, i); ok {
		return f
	}
	if i < 0 || i >= NumField(t) {
		panic("reflect: Field index out of bounds")
	}
	panic("reflect: Field index unavailable")
}

// EmbeddedType follows only pointers to structs when walking a field path.
func EmbeddedType(t Type) Type {
	if elem, ok := pointerTarget(t); ok && Kind(elem) == reflect.Struct {
		return elem
	}
	return t
}

func embeddedStruct(t Type) (Type, int) {
	t = EmbeddedType(t)
	if n, ok := fieldCount(t); ok {
		return t, n
	}
	return t, -1
}

func FieldByName(t Type, name string) (Field, bool) {
	if n, ok := t.(reflect.Type); ok {
		f, found := n.FieldByName(name)
		return nativeField(f), found
	}
	return lookup(t, name)
}

// FieldByIndex returns the field as declared on its immediate parent.
// An empty path selects the root struct itself.
func FieldByIndex(t Type, path []int) Field {
	if len(path) == 0 {
		NumField(t) // An empty path still requires a struct.
		return Field{View: t}
	}
	var f Field
	for j, i := range path {
		if j != 0 {
			t = EmbeddedType(f.View)
		}
		f = FieldAt(t, i)
	}
	if f.Index == nil {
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

// lookup returns the first direct match. Promoted fields must be unique
// at the shallowest matching depth, including paths through the same type.
func lookup(root Type, name string) (Field, bool) {
	type path struct {
		typ       Type
		count     int
		index     []int
		ambiguous bool
	}
	level := []path{{typ: root, count: NumField(root)}}
	seen := map[Type]int{root: 0}
	var next []path
	for len(level) > 0 {
		// IDs assigned this round start at base and follow the order of next.
		base := len(seen)
		var match Field
		for _, p := range level {
			for i := range p.count {
				f := FieldAt(p.typ, i)
				if f.Name == name {
					if p.ambiguous || match.Index != nil {
						return Field{}, false
					}
					f.Index = descend(p.index, i)
					if len(p.index) == 0 {
						return f, true
					}
					match = f
				} else if f.Anonymous && match.Index == nil {
					child, count := embeddedStruct(f.View)
					if count <= 0 {
						continue
					}
					if id, ok := seen[child]; ok {
						if id >= base {
							next[id-base].ambiguous = true
						}
						continue
					}
					seen[child] = len(seen)
					next = append(next, path{child, count, descend(p.index, i), p.ambiguous})
				}
			}
		}
		if match.Index != nil {
			return match, true
		}
		level, next = next, level[:0]
	}
	return Field{}, false
}

// VisibleFields follows declaration order. A shallower match displaces a
// deeper one, and a tie hides both. Only cut cycles on the active path.
func VisibleFields(root Type) []Field {
	var out []Field
	byName := make(map[string]int)
	active := make(map[Type]bool)
	var walk func(Type, int, []int)
	walk = func(t Type, n int, path []int) {
		if n <= 0 || active[t] {
			return
		}
		active[t] = true
		for j := range n {
			f := FieldAt(t, j)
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
				child, count := embeddedStruct(f.View)
				walk(child, count, f.Index)
			}
		}
		delete(active, t)
	}
	walk(root, NumField(root), nil)
	return slices.DeleteFunc(out, func(f Field) bool { return f.Name == "" })
}
