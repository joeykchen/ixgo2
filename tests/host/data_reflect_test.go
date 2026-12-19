//go:build !ixgo2_noreflect

package host_test

import (
	"encoding/json"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectDataRoundtrip(t *testing.T) {
	b := x.Bindings{"encoding/json.Marshal": json.Marshal, "encoding/json.Unmarshal": json.Unmarshal,
		"alias": func(a, b any) (int, bool) { p := a.(*int); *p = 42; return *b.(*int), a == b }}
	ixgotest.CheckBoundString(t, `import "encoding/json"
 type S struct{ A int}
 func run()string{
 var n int
 if x,same:=alias(&n,&n);x!=42||!same||n!=42{return "lost alias"}
 input,err:=json.Marshal(S{42});if err!=nil{return err.Error()}
 var dst map[string]int
 if err=json.Unmarshal(input,&dst);err!=nil{return err.Error()}
 if dst["A"]!=42{return "lost entry"}
 return string(input)
 }`, b, `{"A":42}`)
}

func TestReflectLiteralHostWindow(t *testing.T) {
	// A defined function type bypasses the direct func(string) adapter.
	type reporter func(string)
	checkLiteralWindow(t, reporter(func(s string) { checkMessage(t, s) }))
}
