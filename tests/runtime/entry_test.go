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

func TestInstanceExited(t *testing.T) {
	for _, tc := range []struct {
		name, body         string
		initExit, mainExit bool
	}{
		{"normal", `func main(){}`, false, false},
		{"init", `func init(){os.Exit(0)};func main(){}`, true, true},
		{"main", `func main(){os.Exit(0)}`, false, true},
		{"recovered", `func main(){defer func(){recover()}();os.Exit(0)}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "os";func stop(){os.Exit(0)};`+tc.body, nil)
			for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
				i := ixgotest.Instantiate(t, program)
				if i.Exited() {
					t.Fatal("fresh instance exited")
				}
				if err := i.RunInit(); err != nil || i.Exited() != tc.initExit || i.ExitCode() != 0 {
					t.Fatal(err, i.Exited(), i.ExitCode())
				}
				if code, err := i.RunMain(); code != 0 || err != nil || i.Exited() != tc.mainExit {
					t.Fatal(code, err, i.Exited())
				}
				if err := i.RunInit(); err != nil || i.Exited() {
					t.Fatal(err, i.Exited())
				}
				var exit *x.ExitError
				if _, err := ixgotest.Bind(t, i, "stop").Call(); !errors.As(err, &exit) || i.Exited() {
					t.Fatal(err, i.Exited())
				}
				i.Abort()
				if i.Exited() {
					t.Fatal("Abort recorded a program exit")
				}
			}
		})
	}
}
