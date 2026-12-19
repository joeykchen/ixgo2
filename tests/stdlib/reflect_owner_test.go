package stdlib_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectValueOwnership(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    var state int
    func address()[]any{return []any{&state}}
    func get()int{return state}
    func write(x any){reflect.ValueOf(x).Elem().SetInt(7)}
    func viaSlice(x any){reflect.ValueOf([]any{x}).Index(0).Elem().Elem().SetInt(9)}
    func viaField(x any){
        y:=struct{X any}{x}
        reflect.ValueOf(y).Field(0).Elem().Elem().SetInt(8)
    }
    `, nil)
	owner, other := ixgotest.New(t, p), ixgotest.New(t, p)
	addr := x.Any(ixgotest.Invoke(t, owner, "address").Anys()[0])
	for _, name := range []string{"write", "viaField", "viaSlice"} {
		_, err := ixgotest.Bind(t, other, name).Call(addr)
		if err == nil || !strings.Contains(err.Error(), "another instance") {
			t.Errorf("%s: %v", name, err)
		}
		if got := ixgotest.Invoke(t, owner, "get").Int(); got != 0 {
			t.Errorf("%s changed foreign value to %d", name, got)
		}
	}
	ixgotest.Invoke(t, owner, "write", addr)
	if got := ixgotest.Invoke(t, owner, "get").Int(); got != 7 {
		t.Fatalf("same instance: %d", got)
	}
}
