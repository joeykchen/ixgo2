package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestGenericReflection(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"basic", `type S int;func run()bool{
 a,ok:=reflect.TypeAssert[int](reflect.ValueOf(42))
 b,yes:=reflect.TypeAssert[string](reflect.ValueOf(42))
 return ok&&a==42&&!yes&&b==""&&reflect.TypeFor[int]().Kind()==reflect.Int&&reflect.TypeFor[S]()==reflect.TypeOf(S(0))
 }`},
		{"composite", `type T struct{A int};type U T
func run()bool{
 t:=T{41}; v:=reflect.ValueOf(t)
 s,ok:=reflect.TypeAssert[T](v)
 u,no:=reflect.TypeAssert[U](v)
 return !no&&u.A==0&&ok&&s.A==41&&reflect.TypeFor[T]()==v.Type()&&reflect.TypeFor[*T]()==reflect.TypeOf(&t)&&reflect.TypeFor[[]int]()==reflect.TypeOf([]int(nil))
 }`},
		{"interface", `type Number int
type N interface{Int()int}
func(n Number)Int()int{return int(n)}
func run()bool{
 v:=reflect.ValueOf(Number(42))
 n,ok:=reflect.TypeAssert[N](v)
 return ok&&n.Int()==42&&reflect.TypeFor[any]().Kind()==reflect.Interface&&reflect.TypeFor[N]().Name()=="N"
 }`},
		{"invalid", `func check(v reflect.Value)(msg any){defer func(){msg=recover()}();_,_=reflect.TypeAssert[int](v);return}
func run()bool{
 return check(reflect.Value{})=="reflect: call of reflect.TypeAssert on zero Value"&&check(reflect.ValueOf(struct{n int}{1}).Field(0))=="reflect.TypeAssert: cannot return value obtained from unexported field or method"
}`},
		{"more", `func run()bool{
 return reflect.TypeFor[map[string]int]().Kind()==reflect.Map&&reflect.TypeFor[func(int)]().Kind()==reflect.Func&&reflect.TypeFor[chan int]().Kind()==reflect.Chan
}`},
		{"generic", `func query[T any](v T)bool{
 f:=reflect.TypeFor[T]; g:=reflect.TypeAssert[T]
 _,ok:=g(reflect.ValueOf(v));return ok&&f()==reflect.TypeOf(v)}
 func run()bool{return query(42)&&query("")}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "reflect";`+tc.body, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}
