package engine

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/reflectx"
)

func TestValueViewBoxHelpers(t *testing.T) {
	native := valueView{native: reflect.ValueOf(3)}
	if _, ok := native.scriptKind(); ok || native.boxedType() != nil {
		t.Fatal("native view reported a script type")
	}
	if got := native.typ(); got != reflect.TypeFor[int]() {
		t.Fatalf("native type = %v", got)
	}
	typ := &DynamicType{Kind: Integer}
	boxed := valueView{box: &scriptBox{typ: typ}}
	if kind, ok := boxed.scriptKind(); !ok || kind != Integer || boxed.boxedType() != typ {
		t.Fatal("boxed type helpers lost the dynamic kind")
	}
	if got := boxed.withAccess(reflectx.Public); got.access != reflectx.Public {
		t.Fatal("access was not propagated")
	}
}

func TestValueViewRequireInterface(t *testing.T) {
	valueView{native: reflect.ValueOf(3)}.requireInterface()
	private := valueView{native: reflect.ValueOf(3), access: reflectx.Access(2)}
	defer func() {
		if recover() == nil {
			t.Fatal("private view passed interface check")
		}
	}()
	private.requireInterface()
}
