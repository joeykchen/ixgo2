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

func nativeFields(t reflect.Type) (reflect.Type, []Field[reflect.Type]) {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return t, nil
	}
	fields := make([]Field[reflect.Type], t.NumField())
	for i := range fields {
		f := t.Field(i)
		fields[i] = Field[reflect.Type]{f, f.Type}
	}
	return t, fields
}

func TestFieldPromotion(t *testing.T) {
	fields := Fields[reflect.Type](nativeFields)
	for _, typ := range []reflect.Type{reflect.TypeFor[diamond](), reflect.TypeFor[recursive](), reflect.TypeFor[left]()} {
		want := reflect.VisibleFields(typ)
		got := fields.Visible(typ)
		if len(got) != len(want) {
			t.Fatalf("%v: visible fields %v, want %v", typ, got, want)
		}
		for i, f := range want {
			if !reflect.DeepEqual(got[i].StructField, f) {
				t.Errorf("%v: %v, want %v", typ, got[i], f)
			}
		}
		for _, name := range []string{"leaf", "left", "A", "B", "recursive", "missing"} {
			got, ok := fields.Lookup(typ, name)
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
	if Public.Field(hidden).Field(exported) == Public {
		t.Fatal("private named field lost its restriction")
	}
	hidden.Anonymous = true
	a := Public.Field(hidden)
	if a == Public || a.Field(exported) != Public || a.Inherited().Field(exported) == Public {
		t.Fatal("incorrect access through private embedding")
	}
}
