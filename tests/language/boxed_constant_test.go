package language_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestBoxedConstants(t *testing.T) {
	p := ixgotest.Compile(t, `
type Label string
func (s Label) Text() string { return string(s) }
type Alias = string
func pair() (int, string) {return 42,"ok"}
func two(n,s any)bool{return n==42&&s=="ok"}
func check(a,b any, v ...any)bool{
  return a=="ok" && b==byte(7) && b!=7 && v[0]==float32(1.25) && v[1]=='x' && v[2]==true && v[3]==nil
}
func run()bool{
    const msg Alias="ok"
    const label Label="ok"
    var named any=label
    n,ok:=named.(Label)
    if !ok||n.Text()!=msg||named==msg||!two(pair()) { return false }
    var a any=uint64(1<<63+3)
    if a!=uint64(1<<63+3)||any(uint16(7))==any(uint32(7)){return false}
    return check(msg,byte(7),float32(1.25),'x',true,nil)
}
`, nil)
	for range 3 {
		f := ixgotest.Func(t, p, "run")
		f.Budget = 1
		v, err := f.Call()
		for errors.Is(err, x.ErrBudget) {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
		p = ixgotest.RoundTrip(t, p)
	}
}

func TestBoxedConstantAllocations(t *testing.T) {
	h := x.Bindings{"consume": x.HostSpec{GoFunc: (func(any, any, any) bool)(nil), Invoke: func(f x.CallFrame) {
		f.SetBool(0, f.Any(0) == "constant" && f.Any(1) == 42.125 && f.Any(2) == 123456)
	}}}
	p := ixgotest.Compile(t, `func run()bool{return consume("con"+"stant",42.125,123456)}`, h)
	q := ixgotest.Rebind(t, p, h)
	for _, prog := range []*x.Program{p, q} {
		f := ixgotest.Func(t, prog, "run")
		if n := testing.AllocsPerRun(50, func() {
			v, err := f.Call()
			if err != nil || !v.Bool() {
				t.Fatal(v, err)
			}
		}); n != 0 {
			t.Errorf("constant arguments allocated %v times per call", n)
		}
	}
}

func TestBoxedConstantReflection(t *testing.T) {
	// Register the reflected element type even when the only occurrence
	// is folded. A script pointer must not escape as a native *int.
	p := ixgotest.Compile(t, `import "reflect"
func run() any { return reflect.New(reflect.TypeOf(0)).Interface() }
`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		if _, err := ixgotest.Func(t, prog, "run").Call(); err == nil || !strings.Contains(err.Error(), "*int values are script-only") {
			t.Errorf("unexpected reflected pointer result: %v", err)
		}
	}
}
