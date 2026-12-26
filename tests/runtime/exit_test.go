package runtime_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func runToExit(t *testing.T, f *x.Func, budget int) error {
	t.Helper()
	f.Budget = budget
	_, err := f.Call()
	for n := 0; err == x.ErrBudget && n < 200; n++ {
		_, err = f.Resume()
	}
	if _, idle := f.Resume(); idle != x.ErrIdle {
		t.Fatalf("Resume after %v: %v", err, idle)
	}
	return err
}

func TestScriptExit(t *testing.T) {
	for _, tc := range []struct {
		name, body  string
		code, trace int
	}{
		{"negative", `proc.Exit(-2)`, -2, 0},
		{"zero", `proc.Exit(0)`, 0, 0},
		{"variable", `n:=7; stop:=proc.Exit;stop(n)`, 7, 0},
		{"deferred", `n:=3;defer proc.Exit(n);n++;defer mark(n)`, 3, 4},
		{"panic", `defer proc.Exit(9);panic("no recovery")`, 9, 0},
		{"goexit", `defer proc.Exit(8);runtime.Goexit()`, 8, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import (proc "os";"runtime")
			var trace int
			func mark(i int){trace=trace*10+i}
			func helper(){defer mark(2);`+tc.body+`}
			func main(){defer mark(1);helper();runtime.Goexit()}`, nil)
			inst := ixgotest.New(t, p)
			f := ixgotest.Bind(t, inst, "main")
			for _, budget := range []int{1, 1000} {
				if err := inst.SetGlobal("trace", x.Int(0)); err != nil {
					t.Fatal(err)
				}
				err := runToExit(t, f, budget)
				var exit *x.ExitError
				got, _ := inst.Global("trace")
				if !errors.As(err, &exit) || exit.Code != tc.code || got.Int() != tc.trace || inst.Exited() {
					t.Fatalf("budget %d: %v, trace %d, Exited %v", budget, err, got.Int(), inst.Exited())
				}
			}
		})
	}
}

func TestScriptGoexit(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		trace      int
	}{
		{"nested", `defer mark(3);runtime.Goexit();mark(9)`, 321},
		{"deferred", `defer runtime.Goexit();mark(3)`, 321},
		{"functionValue", `stop:=runtime.Goexit;stop()`, 21},
		{"overridesPanic", `defer runtime.Goexit();panic("old")`, 21},
		{"recoverPanic", `defer func(){if recover()=="inner"{mark(3)}}();defer panic("inner");runtime.Goexit()`, 321},
		{"callerRecover", `defer panic("outer");runtime.Goexit()`, 241},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "runtime"
			var trace int
			func mark(n int){ trace=trace*10+n }
			func helper(){ defer mark(2);`+tc.body+`}
			func main(){
				defer mark(1)
				defer func(){
					if p:=recover();p!=nil{
						if p!="outer"{panic(p)}
						mark(4)
					}
				}()
				helper()
				mark(9)
			}`, nil)
			for _, budget := range []int{1, 1000} {
				inst := ixgotest.New(t, p)
				f := ixgotest.Bind(t, inst, "main")
				err := runToExit(t, f, budget)
				v, _ := inst.Global("trace")
				if !errors.Is(err, x.ErrGoexitDeadlock) || v.Int() != tc.trace {
					t.Fatalf("budget %d: %v, trace %d", budget, err, v.Int())
				}
			}
		})
	}
}

func TestGoexitSuspension(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
	var count int
	func worker(){defer func(){pause();if recover()==nil{count++}}();runtime.Goexit()}
	func f(){defer func(){count+=10}();worker();count+=100}`, x.Bindings{"pause": x.Yield{}})
	inst := ixgotest.New(t, p)
	f := ixgotest.Bind(t, inst, "f")
	for n := range 2 {
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if n == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.Resume(); err != x.ErrGoexitDeadlock {
			t.Fatal(err)
		}
	}
	v, _ := inst.Global("count")
	if v.Int() != 11 {
		t.Fatal(v)
	}
}

func TestExitDuringInit(t *testing.T) {
	_, err := ixgotest.Compile(t, `import ("os";"runtime")
	func init(){runtime.Goexit();os.Exit(-1)}
	func main(){os.Exit(-2)}`, nil).New()
	if !errors.Is(err, x.ErrGoexitDeadlock) {
		t.Fatal(err)
	}
	_, err = ixgotest.Compile(t, `import "os";func init(){os.Exit(-2)}`, nil).New()
	var exit *x.ExitError
	if !errors.As(err, &exit) || exit.Code != -2 {
		t.Fatal(err)
	}
}

func TestExitPreservesHostCancellation(t *testing.T) {
	cancel := errors.New("host cancellation")
	stop := func() { panic(cancel) }
	hosts := x.Bindings{
		"stop":  stop,
		"other": func() { panic("worker cancellation") },
		"visit": func(cb func()) { defer stop(); cb() },
	}
	p := ixgotest.Compile(t, `
		import ("iter"; "os"; "runtime")
		func exit(){ defer os.Exit(1); stop() }
		func goexit(){ defer runtime.Goexit(); stop() }
		func visit(func())
		func callbackExit(){
			defer func(){ recover() }()
			visit(func(){ runtime.Goexit() })
		}
		func workerExit(){
			defer func(){ go os.Exit(2); select{} }()
			stop()
		}
		func rootExit(){
			ready := make(chan int)
			go func(){ defer func(){ close(ready); select{} }(); stop() }()
			<-ready
			os.Exit(3)
		}
		func iteratorExit(){
			next, _ := iter.Pull(func(yield func(int) bool){ os.Exit(4) })
			defer next()
			stop()
		}
		func twoCancellations(){
			defer func(){
				go func(){ defer os.Exit(5); other() }()
				select{}
			}()
			stop()
		}`, hosts)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, hosts)} {
		for _, name := range []string{"exit", "goexit", "callbackExit", "workerExit", "rootExit", "iteratorExit", "twoCancellations"} {
			f := ixgotest.Func(t, prog, name)
			f.PropagateHostPanics = true
			for _, budget := range []int{1, x.DefaultBudget} {
				got := callbackPanic(func() { runToExit(t, f, budget) })
				if _, err := f.Resume(); got != cancel || err != x.ErrIdle {
					t.Errorf("%s budget %d: panic %v, resume %v", name, budget, got, err)
				}
			}
		}
	}
}

func TestProcessOperationsCannotBindToHost(t *testing.T) {
	for name, fn := range (x.Bindings{
		"os.Exit":              func(int) {},
		"runtime.Goexit":       func() {},
		"runtime.Gosched":      func() {},
		"runtime.NumGoroutine": func() int { return 0 },
	}) {
		if _, err := compiler.Compile("bad.go", "package main", x.Bindings{name: fn}); err == nil {
			t.Fatalf("accepted a native replacement for %s", name)
		}
	}
}

func TestScriptFatal(t *testing.T) {
	for _, tc := range []struct{ call, want string }{
		{`log.Fatal("stop", 1)`, "stop1\n"},
		{`log.Fatalf("stop %d\n", 2)`, "stop 2\n"},
		{`log.Fatalln("stop", 3)`, "stop 3\n"},
	} {
		var buf bytes.Buffer
		bindings := x.PrintBindings(&buf)
		p := ixgotest.Compile(t, `import "log"
		func run(){ defer panic("unreachable"); `+tc.call+` }`, bindings)
		for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
			buf.Reset()
			err := runToExit(t, ixgotest.Func(t, program, "run"), 1)
			exit, ok := errors.AsType[*x.ExitError](err)
			if !ok || exit.Code != 1 || buf.String() != tc.want {
				t.Fatalf("%s: got %q, %v", tc.call, buf.String(), err)
			}
		}
	}
}
