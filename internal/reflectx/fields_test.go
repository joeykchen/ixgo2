package reflectx

import (
	"reflect"
	"testing"
)

type leaf struct{ A, B int }
type left struct{ leaf }
type right struct{ *leaf }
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

var nativeFields = Fields[reflect.Type]{
	Struct: func(t reflect.Type) (reflect.Type, int) {
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return t, -1
		}
		return t, t.NumField()
	},
	Field: func(t reflect.Type, i int) Field[reflect.Type] {
		f := t.Field(i)
		f.Index = nil // Script declarations store no lookup path.
		return Field[reflect.Type]{f, f.Type}
	},
}

func TestFieldPromotion(t *testing.T) {
	type cycle struct {
		first
		second
	}
	for _, typ := range []reflect.Type{
		reflect.TypeFor[diamond](), reflect.TypeFor[recursive](),
		reflect.TypeFor[left](), reflect.TypeFor[cycle](),
	} {
		want := reflect.VisibleFields(typ)
		got := nativeFields.Visible(typ)
		if len(got) != len(want) {
			t.Fatalf("%v: visible fields %v, want %v", typ, got, want)
		}
		for i, f := range want {
			if !reflect.DeepEqual(got[i].StructField, f) {
				t.Errorf("%v: %v, want %v", typ, got[i], f)
			}
			if field := nativeFields.ByIndex(typ, f.Index); !reflect.DeepEqual(field.StructField, typ.FieldByIndex(f.Index)) {
				t.Errorf("%v: path %v returned %v", typ, f.Index, field)
			}
		}
		for _, name := range []string{"leaf", "left", "A", "B", "recursive", "missing"} {
			got, ok := nativeFields.Lookup(typ, name)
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
	same := func(a, b reflect.Type) bool { return a == b }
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
		if nativeFields.Identical(src, dst, false, same) != src.AssignableTo(dst) ||
			nativeFields.Identical(src, dst, true, same) != src.ConvertibleTo(dst) {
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
