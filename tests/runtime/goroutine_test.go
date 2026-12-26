package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestSpawnBudgetAndCancel(t *testing.T) {
	p := ixgotest.Compile(t, `
		var n int
		func busy(){for {n++}}
		func run(){go busy();select{}}
		func done()bool {c:=make(chan int);go close(c);_,ok:=<-c;return !ok}
	`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 13
	if _, err := f.Call(); err != x.ErrBudget {
		t.Fatal(err)
	}
	if _, err := f.Resume(); err != x.ErrBudget {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	n, _ := i.Global("n")
	if n.Int() < 1 || n.Int() > 26 {
		t.Fatal(n)
	}
	if _, err := f.Resume(); err != x.ErrIdle {
		t.Fatal(err)
	}
	if !ixgotest.Invoke(t, i, "done").Bool() {
		t.Fatal("go close failed")
	}
	if after, _ := i.Global("n"); after.Int() != n.Int() {
		t.Fatal("task survived cancellation")
	}
}

func TestSpawnBlockedGroup(t *testing.T) {
	p := ixgotest.Compile(t, `
		var input=make(chan int,1)
		func run()int {c:=make(chan int);go func(){c<- <-input}();return <-c}
		func wake(){input<-42}
	`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	if _, err := f.Call(); !errors.Is(err, x.ErrWouldBlock) {
		t.Fatal(err)
	}
	ixgotest.Invoke(t, i, "wake")
	v, err := f.Resume()
	if err != nil || v.Int() != 42 {
		t.Fatalf("got %v, %v", v, err)
	}
}

// Channels determine the order of observations. In particular,
// closing start publishes mutations made after the go statement to its worker.
func TestGoStatementSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"freezeCall", `func run()int{
			start:=make(chan bool);out:=make(chan int);base,n:=3,4
			f:=func(v int){<-start;out<-base+v}
			go f(n)
			f=func(int){out<-99};base,n=8,9;close(start)
			return <-out
		}`, 12},
		{"loopCapture", `func run()int{
			start:=make(chan bool);out:=make(chan int)
			for i:=0;i<4;i++ {go func(){<-start;out<-1<<i}()}
			close(start)
			mask:=0;for range 4{mask|= <-out};return mask
		}`, 15},
		{"pointerReceiver", `type counter struct{n int}
		type task interface{add(<-chan bool, chan<- bool)}
		func(c *counter)add(start <-chan bool,done chan<- bool){defer close(done);<-start;c.n+=3}
		func run()int{
			start,done:=make(chan bool),make(chan bool)
			c:=counter{4}; var f task=&c
			go f.add(start,done)
			f=nil;c.n=8;close(start);<-done;return c.n
		}`, 11},
		{"workerRecover", `func run()int{
			out:=make(chan int)
			go func(){
				n:=1
				defer func(){out<-n}()
				defer func(){if recover()=="worker"{n=n*10+3}}()
				defer func(){n=n*10+2}()
				panic("worker")
			}()
			return <-out
		}`, 123},
		{"workerGoexit", `import "runtime"
		func run()int{
			out:=make(chan int)
			go func(){
				defer close(out)
				defer func(){if recover()==nil{out<-23}}()
				runtime.Goexit()
				out<-99
			}()
			v:=<-out;if _,ok:=<-out;ok{return -1};return v
		}`, 23},
		{"selectHandshake", `func run()int{
			q,reply:=make(chan int),make(chan int);var off chan int
			calls:=0;arg:=func()int{calls++;return 40}
			go func(){
				select{case v,ok:= <-q:if ok{select{case reply<-v:case <-off:}};case off<-1:}
			}()
			select{case q<-arg():case off<-arg():}
			select{case v:= <-reply:return v+calls;case <-off:return -1}
		}`, 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{1, 7, 1000} {
				f := ixgotest.Func(t, p, "run")
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 1000 && err == x.ErrBudget; n++ {
					v, err = f.Resume()
				}
				if err != nil || v.Int() != tc.want {
					t.Fatalf("budget %d: got %v, %v; want %d", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}

func TestGoStatementWorkerFailure(t *testing.T) {
	// The parent cannot recover a panic from a different goroutine.
	panics := ixgotest.Compile(t, `func run(){
		defer func(){recover()}()
		go func(){panic("worker")}()
		select{}
	}`, nil)
	exits := ixgotest.Compile(t, `import "os"
	func run(){
		defer panic("parent defer")
		go func(){defer panic("worker defer");os.Exit(17)}()
		select{}
	}`, nil)
	for _, budget := range []int{1, 1000} {
		var fault *x.PanicError
		if err := runToExit(t, ixgotest.Func(t, panics, "run"), budget); !errors.As(err, &fault) || fault.Value != "worker" {
			t.Fatalf("budget %d: %v", budget, err)
		}
		var exit *x.ExitError
		if err := runToExit(t, ixgotest.Func(t, exits, "run"), budget); !errors.As(err, &exit) || exit.Code != 17 {
			t.Fatalf("budget %d: %v", budget, err)
		}
	}
}

func TestSpawnYieldAndExit(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
		func run()int { ch:=make(chan int);go func(){pause();ch<-42}();return <-ch }
		func leave(){go func(){pause()}();runtime.Goexit()}
	`, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	for _, name := range []string{"run", "leave"} {
		f := ixgotest.Bind(t, i, name)
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if _, err := f.Call(); err != x.ErrBusy {
			t.Fatal(err)
		}
		v, err := f.Resume()
		if name == "leave" && err != x.ErrGoexitDeadlock || name == "run" && (err != nil || v.Int() != 42) {
			t.Fatalf("%s: %v %v", name, v, err)
		}
		if _, err = f.Resume(); err != x.ErrIdle {
			t.Fatal(err)
		}
	}
}

// The workers and the caller each use less than one quantum per turn.
// Gosched rotates the script queue even across single-instruction resumes.
func TestScriptGosched(t *testing.T) {
	p := ixgotest.Compile(t, `
		import "runtime"
		var trace int
		func worker(id int) {
			trace = trace*10 + id
			runtime.Gosched()
			trace = trace*10 + id
		}
		func run() int {
			runtime.Gosched()
			go worker(1)
			go worker(2)
			yield := runtime.Gosched
			yield()
			trace = trace*10 + 3
			runtime.Gosched()
			return trace
		}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, 12312)
}

func TestScriptNumGoroutine(t *testing.T) {
	p := ixgotest.Compile(t, `
		import "runtime"
		func run() bool {
			count := runtime.NumGoroutine
			if count() != 1 { return false }
			wait := make(chan int)
			go func() { <-wait }()
			go func() {}()
			if runtime.NumGoroutine() != 3 { return false }
			runtime.Gosched()
			if count() != 2 { return false }
			close(wait)
			runtime.Gosched()
			return runtime.NumGoroutine() == 1
		}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestInstanceTaskLimit(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
	func run(n int) int {
		for range n { go func(){ select{} }() }
		return runtime.NumGoroutine()
	}`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, limit := range []int{-1, 1} {
			if _, err := p.Instantiate(x.InstanceConfig{MaxTasks: limit}); err == nil {
				t.Fatalf("accepted %d", limit)
			}
		}
		for _, configured := range []int{0, 2, 4, x.DefaultMaxTasks + 1} {
			i, err := p.NewWithConfig(x.InstanceConfig{MaxTasks: configured})
			if err != nil {
				t.Fatal(err)
			}
			f := ixgotest.Bind(t, i, "run")
			limit := configured
			if limit == 0 {
				limit = x.DefaultMaxTasks
			}
			_, err = f.Call(x.Int(limit))
			if fault, ok := errors.AsType[*x.PanicError](err); !ok || fault.Value != "script goroutine limit exceeded" {
				t.Fatalf("limit=%d overflow: %v", limit, err)
			}
			if v, err := f.Call(x.Int(limit - 1)); err != nil || v.Int() != limit {
				t.Fatalf("limit=%d: got %v, %v", limit, v, err)
			}
		}
	}
}

// A loop that explicitly collects must not run a full quantum of GCs
// while a peer is runnable. A blocked peer must not stall the collector.
func TestScriptGCYield(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"
	func run() int {
		n := 0
		done := make(chan int)
		go func() {
			for n < 4 {
				n++
				runtime.GC()
			}
			done <- n
		}()
		runtime.Gosched()
		first := n
		return first*10 + <-done
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, 14)
}
