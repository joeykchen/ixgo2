package image_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageReflectVariadic(t *testing.T) {
	for _, tc := range []struct{ elem, arg string }{
		{"*int", "new(int)"},
		{"map[string]int", `map[string]int{"n":42}`},
		{"struct{}", "struct{}{}"},
		{"reflect.Value", "reflect.ValueOf(3)"},
		{"int", "42"},
		{"struct{N int}", "struct{N int}{42}"},
		{"any", "42"},
	} {
		t.Run(tc.elem, func(t *testing.T) {
			src := fmt.Sprintf(`import "reflect"
 func Run()int{
    n:=-1
    f:=reflect.ValueOf(func(v ...%s){n=len(v)})
    f.Call(nil)
    if n!=0{return -1}
    f.Call([]reflect.Value{reflect.ValueOf(%s)})
    return n
 }`, tc.elem, tc.arg)
			p := ixgotest.Compile(t, src, nil)
			for generation := range 3 {
				if generation > 0 {
					p = ixgotest.RoundTrip(t, p)
				}
				if n := ixgotest.Run(t, p, "Run").Int(); n != 1 {
					t.Fatal(n)
				}
			}
		})
	}
}
