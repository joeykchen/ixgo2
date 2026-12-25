package language_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestMultipleResults(t *testing.T) {
	p := ixgotest.Compile(t, `var a,b=pair(10)
    func pair(n int)(int,int){ return n,n+1 }
    func forward(n int)(int,int){ return pair(n) }
    func sub(a,b int) int{return a-b}
    func run()(left int,right string){
        x,y:=forward(b)
        x,y=y,x
        left=x*y+a+sub(pair(3))
        right="ok"
        return
    }`, nil)
	f := ixgotest.Func(t, p, "run")
	v := ixgotest.Call(t, f)
	if !reflect.DeepEqual(v.Interface(), []any{141, "ok"}) {
		t.Fatal(v.Interface())
	}
	if r := v.Results(); len(r) != 2 || r[0].Int() != 141 || r[1].Text() != "ok" {
		t.Fatal(r)
	}
}

func TestReturnValuesSurviveYield(t *testing.T) {
	p := ixgotest.Compile(t, `func values()(int,float64){pause();return 4,1.5}
    func run()float64{n,x:=values();return float64(n)*x}`, x.Bindings{"pause": x.Yield{}})
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for name, want := range map[string]any{"run": 6.0, "values": []any{4, 1.5}} {
			f := ixgotest.Func(t, prog, name)
			if v, err := f.Call(); err != x.ErrYield || len(v.Results()) != 0 {
				t.Fatal(name, v, err)
			}
			if v, err := f.Resume(); err != nil || !reflect.DeepEqual(v.Interface(), want) {
				t.Fatal(name, v, err)
			}
		}
	}
}

func TestLiveOperandsAcrossCalls(t *testing.T) {
	p := ixgotest.Compile(t, `
var saved int
func wait(k int) int { pause(); return k*2 }
func pair(a,b int) (int,int) { return b+1, a+1 }
func note(a,b int) int { saved = 100*a+b; return 999 }
func unexpected() bool { panic("short circuit") }
func run(k int) (int, bool, float64) {
	a,b := k+1, k+2
	next := func() int { a++; return a }
	a,b = pair(a*b + wait(k+3), next()+b)
	defer note(a+b,a-b)
	ok := (a < b) && (b-a > k || unexpected()) && (a+b != 0)
	return a*b + (a-b)*(a+b), ok, float64(a+b)/float64(b-a)
}`, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	if _, err := f.Call(x.Int(2)); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	f.Budget = 1
	v, err := f.Call(x.Int(2))
	yields := 0
	for n := 0; n < 256 && (err == x.ErrBudget || err == x.ErrYield); n++ {
		if err == x.ErrYield {
			yields++
		}
		v, err = f.Resume()
	}
	if err != nil || yields != 1 {
		t.Fatalf("yielded %d times, err = %v", yields, err)
	}
	// The first argument (12+10) was live while next changed a.
	if want := []any{-241, true, 32.0 / 14}; !reflect.DeepEqual(v.Interface(), want) {
		t.Fatalf("got %v, want %v", v.Interface(), want)
	}
	if s, ok := i.Global("saved"); !ok || s.Int() != 3186 {
		t.Fatalf("deferred arguments: %v", s)
	}
}
