package language_test

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestUnevaluatedLayout(t *testing.T) {
	const src = `import u "unsafe"
	type Item struct{A byte;B int64;C string}
	func fail()Item{panic("must not evaluate")}
	func run()(uintptr,uintptr,uintptr){
	    return u.Sizeof(fail()),u.Alignof(fail().B),u.Offsetof(fail().C)
	}`
	type item struct {
		A byte
		B int64
		C string
	}
	v := item{}
	want := []any{unsafe.Sizeof(v), unsafe.Alignof(v.B), unsafe.Offsetof(v.C)}
	got := ixgotest.Run(t, ixgotest.Compile(t, src, nil), "run").Interface()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
