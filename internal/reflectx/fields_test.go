package reflectx

import (
	"reflect"
	"testing"
)

type leaf struct{ A, B int }
type blanks struct {
	leaf
	_ int32
	_ bool
}
type left struct{ blanks }
type right struct{ *blanks }
type diamond struct {
	left
	right
	B int
}
type recursive struct {
	*recursive
	left
	A string
}

type first struct{ *second }
type second struct{ *first }

func TestFieldPromotion(t *testing.T) {
	type cycle struct {
		first
		second
	}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[diamond](), reflect.TypeFor[recursive](),
		reflect.TypeFor[left](), reflect.TypeFor[cycle](),
		reflect.TypeFor[blanks](),
	} {
		want := reflect.VisibleFields(typ)
		got := VisibleFields(typ)
		if len(got) != len(want) {
			t.Fatalf("%v: visible fields %v, want %v", typ, got, want)
		}
		for i, f := range want {
			if !reflect.DeepEqual(got[i].StructField, f) {
				t.Errorf("%v: %v, want %v", typ, got[i], f)
			}
			if field := FieldByIndex(typ, f.Index); !reflect.DeepEqual(field.StructField, typ.FieldByIndex(f.Index)) {
				t.Errorf("%v: path %v returned %v", typ, f.Index, field)
			}
		}
		for _, name := range []string{"leaf", "blanks", "left", "A", "B", "_", "recursive", "missing"} {
			got, ok := lookup(typ, name)
			want, found := typ.FieldByName(name)
			if ok != found || !reflect.DeepEqual(got.StructField, want) {
				t.Errorf("%v.%s: %v %v, want %v %v", typ, name, got, ok, want, found)
			}
		}
	}
}

func TestAccessThroughEmbedding(t *testing.T) {
	hidden := reflect.StructField{PkgPath: "test"}
	exported := reflect.StructField{Name: "A"}
	if Public.Inherited() != Public {
		t.Fatal("public field lost access")
	}
	if Public.Field(hidden).Field(exported) == Public {
		t.Fatal("private named field lost its restriction")
	}
	hidden.Anonymous = true
	a := Public.Field(hidden)
	if a == Public || a.Field(exported) != Public || a.Inherited().Field(exported) == Public {
		t.Fatal("incorrect access through private embedding")
	}
}

func TestFieldIdentity(t *testing.T) {
	type ID int
	same := func(a, b Type) bool { return a == b }
	src := reflect.TypeFor[struct{ A int }]()
	for _, dst := range []reflect.Type{
		src,
		reflect.TypeFor[struct {
			A int `json:"a"`
		}](),
		reflect.TypeFor[struct{ A ID }](),
		reflect.TypeFor[struct{ B int }](),
		reflect.TypeFor[struct{}](),
	} {
		if IdenticalFields(src, dst, false, same) != src.AssignableTo(dst) ||
			IdenticalFields(src, dst, true, same) != src.ConvertibleTo(dst) {
			t.Errorf("field identity %v -> %v", src, dst)
		}
	}
}

func TestImplements(t *testing.T) {
	type methods map[string]int
	have := methods{"Read": 1, "Write": 2}
	if !Implements(have, nil) || !Implements(have, methods{"Write": 0}) ||
		Implements(nil, have) || Implements(have, methods{"Close": 0}) {
		t.Fatal("method coverage must use keys alone")
	}
}

func TestScriptFields(t *testing.T) {
	native := reflect.TypeFor[leaf]()
	child := &ScriptType{
		Display: "T", TypeName: "T", Path: "p", ReflectKind: reflect.Struct, IsComparable: true,
		Fields: []Field{{StructField: reflect.StructField{Name: "Nested"}, View: native}},
	}
	ptr := Indirect{Elem: child, Pointer: true}
	root := &ScriptType{
		ReflectKind: reflect.Struct,
		Fields:      []Field{{StructField: reflect.StructField{Name: "T", Anonymous: true}, View: ptr}},
	}
	if ptr.String() != "*T" || !ptr.Comparable() || child.Name() != "T" || child.PkgPath() != "p" || !child.Comparable() {
		t.Fatal(ptr)
	}
	got, ok := FieldByName(root, "Nested")
	if !ok || !reflect.DeepEqual(got.Index, []int{0, 0}) || got.View != native {
		t.Fatal(got, ok)
	}
	if got := FieldByIndex(root, nil); got.View != root || got.Index != nil {
		t.Fatal(got)
	}
	if got := FieldByIndex(root, []int{0, 0}); got.View != native || !reflect.DeepEqual(got.Index, []int{0}) {
		t.Fatal(got)
	}
	if got := FieldByIndex(root, []int{0, 0, 1}); got.Name != "B" || got.View != reflect.TypeFor[int]() {
		t.Fatal(got)
	}
	if got, ok := FieldType(root, 0); !ok || got != ptr {
		t.Fatal(got, ok)
	}
	if _, ok := FieldType(root, -1); ok {
		t.Fatal("negative field index")
	}
	if got, ok := FieldType(native, 0); !ok || got != reflect.TypeFor[int]() {
		t.Fatal(got, ok)
	}
}

func TestSliceArrayTarget(t *testing.T) {
	elem := reflect.TypeFor[int]()
	slice := Indirect{Elem: elem}
	array := &ScriptType{ReflectKind: reflect.Array, Elem: elem}
	ptr := Indirect{Elem: array, Pointer: true}
	if slice.String() != "[]int" || slice.Comparable() || slice.Name() != "" || slice.PkgPath() != "" || Elem(array) != elem {
		t.Fatal(slice)
	}
	if SliceArrayTarget(slice, array) != array || SliceArrayTarget(slice, ptr) != array || SliceArrayTarget(array, slice) != nil || SliceArrayTarget(slice, slice) != nil {
		t.Fatal("incorrect slice conversion target")
	}
}
