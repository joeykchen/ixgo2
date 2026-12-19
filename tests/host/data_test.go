package host_test

import (
	"encoding/json"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDynamicPrintData(t *testing.T) {
	ixgotest.CheckBoundString(t, `import "fmt"
 type S struct{A int}
 type Fields struct{X []int}
 type Text struct{A int}
 func(t Text)String()string{return "ok"}
 type Both int
 func(Both)String()string{return "bad"}
 func(Both)Error()string{return "err"}
 func run()string{
 var s any=S{42};var t any=Text{3};var b any=Both(2)
 return fmt.Sprintf("%v/%v",s,any(S{42}))+"/"+fmt.Sprint(s)+"/"+fmt.Sprint(t,b)+"/"+fmt.Sprintf("%+v",Fields{[]int{42}})
 }`, nil, "{42}/{42}/{42}/ok err/{X:[42]}")
}

func TestWithNativeData(t *testing.T) {
	b := x.Bindings{
		"encode": x.HostFunc[func(any) string](func(f x.CallFrame) {
			err := f.WithNative(0, func(v any) error { b, e := json.Marshal(v); f.SetString(0, string(b)); return e })
			if err != nil {
				panic(err)
			}
		}),
		"decode": x.HostFunc[func(string, any) error](func(f x.CallFrame) {
			f.SetError(0, f.WithNative(1, func(v any) error { return json.Unmarshal([]byte(f.String(0)), v) }))
		}),
	}
	ixgotest.CheckBoundString(t, `type T struct{A int;B []int;C [2]int}
 func run()string{
  var t T
  if err:=decode("{\"A\":42,\"B\":[2]}",&t);err!=nil{return err.Error()}
  var m map[string]int
  if err:=decode("{\"a\":42}",&m);err!=nil{return err.Error()}
  if m["a"]!=t.A||t.A!=42{return "lost write"}
  return encode(t)
 }`, b, `{"A":42,"B":[2],"C":[0,0]}`)
}

func TestPrintFunction(t *testing.T) {
	ixgotest.CheckBoundString(t, `import "fmt"
 func value()int{return 42}
 func run()string{ if fmt.Sprint(value)==""{return "missing"};return "ok" }`, nil, "ok")
}
