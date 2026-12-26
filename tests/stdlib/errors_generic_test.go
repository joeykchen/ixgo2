package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestAsType(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"native", `func run()bool{
 e:=errors.New("x")
 v,ok:=errors.AsType[error](e)
 n,no:=errors.AsType[error](nil)
 return ok&&!no&&v==e&&n==nil
 }`},
		{"wrapped", `type Wrapper struct{err error}
func(w Wrapper) Error()string{return "wrapped"}
func(w Wrapper) Unwrap()error{return w.err}
func run()bool{
 e:=Wrapper{Wrapper{E(17)}}
 a,ok:=errors.AsType[E](e)
 b,no:=errors.AsType[E](errors.New("other"))
 return ok&&a==17&&!no&&b==0
 }`},
		{"multi", `type Multi struct{kids []error}
func(e Multi) Error()string{return "multi"}
func(e Multi) Unwrap()[]error{return e.kids}
func run()bool{
 a,ok:=errors.AsType[E](Multi{[]error{nil,Multi{[]error{E(7)}},E(9)}})
 return ok&&a==7
 }`},
		{"custom", `type Marker int
func(m Marker) Error()string{return "custom"}
func(m Marker) As(out any)bool{if p,ok:=out.(*E);ok{*p=E(m);return m>0};return false}
func run()bool{
 a,ok:=errors.AsType[E](Marker(11))
 b,no:=errors.AsType[E](Marker(-1))
 return ok&&a==11&&!no&&b==0
 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "errors"
type E int
func(e E) Error()string{return "E"}
`+tc.body, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

func TestWrappedScriptErrors(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("errors";"fmt")
	type Code string
	func (e Code) Error() string { return string(e) }
	type Problem struct { calls int }
	func (p *Problem) Error() string { p.calls++; return "problem" }
	func run() bool {
		code:=Code("code")
		single:=fmt.Errorf("x: %w",code)
		var dst Code
		if single.Error()!="x: code" || errors.Unwrap(single)!=code || !errors.As(single,&dst) || dst!=code || !errors.Is(single,code) {return false}

		var p *Problem
		w:=fmt.Errorf("x: %w",p)
		if w.Error()!="x: <nil>" || errors.Unwrap(w)!=p {return false}

		p=&Problem{}
		var wrapped error=p
		w=fmt.Errorf("%T: %w",code,wrapped)
		if p.calls!=1 || w.Error()!="main.Code: problem" || errors.Unwrap(w)!=p {return false}
		if v,ok:=errors.AsType[*Problem](w); !ok || v!=p {return false}

		native:=errors.New("native")
		args:=[]any{p,native}
		format:="%[2]w then %[1]w"
		both:=fmt.Errorf(format,args...)
		var out *Problem
		return both.Error()=="native then problem" && p.calls==2 && args[0]==p &&
			errors.Unwrap(both)==nil && errors.Is(both,native) && errors.Is(both,p) &&
			errors.As(both,&out) && out==p
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
