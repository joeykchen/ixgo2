package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestProgramExit(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"
var N=2
func leave(){defer func(){N++}();os.Exit(-7)}
func main(){defer func(){N*=10}();leave(); N=100}
func value()int{return N}`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.Instantiate(t, p)
		value := ixgotest.Bind(t, i, "value")
		i.SetPanic(func(*x.PanicInfo) { t.Fatal("reported exit as panic") })
		i.SetUnhandledPanic(func(x.PanicError) { t.Fatal("reported exit as unhandled panic") })
		for _, want := range []int{10, 30, 310} {
			for range 2 {
				code, err := i.RunMain()
				n, _ := i.Global("N")
				if err != nil || code != -7 || i.ExitCode() != code || n.Int() != want {
					t.Fatal(code, err, i.ExitCode(), n)
				}
				if v, e := value.Call(); e != nil || v.Interface() != nil {
					t.Fatal(v, e)
				}
			}
			if err := i.RunInit(); err != nil || i.ExitCode() != 0 {
				t.Fatal(err, i.ExitCode())
			}
		}
		v, e := value.Call()
		if e != nil || v.Int() != 310 {
			t.Fatal(v, e)
		}
	}
}

func TestProgramExitUnwind(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code, n    int
		fail       bool
	}{
		{"caught", `func main(){defer func(){if recover()!=nil{N=2}}();os.Exit(7)}`, 0, 2, false},
		{"panic", `func main(){defer func(){panic(9)}();os.Exit(7)}`, 2, 0, true},
		{"zero", `func main(){defer func(){N++}();os.Exit(0)}`, 0, 1, false},
		{"worker", `func main(){c:=make(chan int);go func(){defer func(){N++}();os.Exit(7)}();<-c}`, 7, 1, false},
		{"init", `func init(){N++;os.Exit(11)};func init(){N+=10};func main(){N+=2}`, 11, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := ixgotest.Instantiate(t, ixgotest.Compile(t, `import "os";var N int;`+tc.body, nil))
			if e := i.RunInit(); e != nil {
				t.Fatal(e)
			}
			for range 2 {
				code, e := i.RunMain()
				n, _ := i.Global("N")
				var p *x.PanicError
				if code != tc.code || (e != nil) != tc.fail || n.Int() != tc.n || tc.fail && (!errors.As(e, &p) || i.ExitCode() != 0) {
					t.Fatal(code, e, n, i.ExitCode())
				}
			}
		})
	}
}

func TestProgramMainMissing(t *testing.T) {
	i := ixgotest.Instantiate(t, ixgotest.Compile(t, `func helper(){}`, nil))
	if code, e := i.RunMain(); code != 2 || e == nil || i.ExitCode() != 0 {
		t.Fatal(code, e)
	}
	i.Abort()
	if code, e := i.RunMain(); code != 0 || e != nil {
		t.Fatal(code, e)
	}
}

func TestCallOnce(t *testing.T) {
	p := ixgotest.Compile(t, `import "os"
var N int
func Add(n int)int{N+=n;return N}
func Exit(){defer func(){N++}();os.Exit(7)}
`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		if _, err := i.CallOnce("Missing"); err == nil {
			t.Fatal("missing function accepted")
		}
		var exit *x.ExitError
		if _, err := i.CallOnce("Exit"); !errors.As(err, &exit) || exit.Code != 7 {
			t.Fatal(err)
		}
		for _, want := range []int{21, 42} {
			if v, err := i.CallOnce("Add", x.Int(21)); err != nil || v.Int() != want {
				t.Fatal(v, err)
			}
		}
	}
}

func TestCallOnceCancelsParkedHost(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"yield", "pause()", x.ErrYield},
		{"budget", "for{}", x.ErrBudget},
		{"blocked", "select{}", x.ErrWouldBlock},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleaned := 0
			b := x.Bindings{"pause": x.Yield{}, "visit": func(cb func()) { defer func() { cleaned++ }(); cb() }}
			p := ixgotest.Compile(t, `func visit(func());func New(){visit(func(){`+tc.body+`})}`, b)
			for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
				cleaned = 0
				i, err := prog.NewWithConfig(x.InstanceConfig{Budget: 128})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := i.CallOnce("New"); err != tc.want || cleaned != 1 {
					t.Fatalf("call: %v, host cleanups: %d", err, cleaned)
				}
			}
		})
	}
}
