package runtime_test

import (
	"context"
	"runtime"
	"strconv"
	"testing"
	"testing/synctest"
	"weak"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestChannelBetweenCalls(t *testing.T) {
	p := ixgotest.Compile(t, `
		var a, b = make(chan int), make(chan int)
		var n int
		func receive() int {
			select {
			case v := <-a: return v
			case v, ok := <-b: if !ok { return -1 }; n++; return v*2
			}
		}
		func offer() bool { select {case b <- 21: return true; default:return false} }
		func closeB(){close(b)}
	`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		r, send := ixgotest.Bind(t, i, "receive"), ixgotest.Bind(t, i, "offer")
		r.Budget = 1
		_, err := r.Call()
		for steps := 0; err == x.ErrBudget && steps < 50; steps++ {
			_, err = r.Resume()
		}
		if err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if _, err = r.Resume(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		if !ixgotest.Call(t, send).Bool() || ixgotest.Call(t, send).Bool() {
			t.Fatal("must deliver exactly once")
		}
		ixgotest.Invoke(t, i, "closeB")
		if n, _ := i.Global("n"); n.Int() != 0 {
			t.Fatal("peer ran without Resume")
		}
		v, err := r.Resume()
		if err != x.ErrBudget {
			t.Fatal("resumed without respecting budget", err)
		}
		for steps := 0; err == x.ErrBudget && steps < 50; steps++ {
			v, err = r.Resume()
		}
		if err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestChannelDiscard(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		var ch=make(chan int)
		func send(){ch<-42}
		func receive()int{select{case v:=<-ch:return v;default:return -1}}
		func closeCh(){close(ch)}
	`, nil))
	send, recv := ixgotest.Bind(t, i, "send"), ixgotest.Bind(t, i, "receive")
	for _, mode := range []string{"cancel", "context", "abort", "close"} {
		if _, err := send.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		switch mode {
		case "cancel":
			if err := send.Cancel(); err != nil {
				t.Fatal(err)
			}
		case "context":
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := send.ResumeContext(ctx); err != context.Canceled {
				t.Fatal(err)
			}
		case "abort":
			i.Abort()
			if err := i.RunInit(); err != nil {
				t.Fatal(err)
			}
		case "close":
			ixgotest.Invoke(t, i, "closeCh")
			if v := ixgotest.Call(t, recv); v.Int() != 0 {
				t.Fatal(v)
			}
			if _, err := send.Resume(); err == nil {
				t.Fatal("send on closed channel succeeded")
			}
			continue
		}
		if v := ixgotest.Call(t, recv); v.Int() != -1 {
			t.Fatal(mode, v)
		}
		if mode == "abort" {
			if _, err := send.Resume(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestChannelParkedCallback(t *testing.T) {
	stops := 0
	i := ixgotest.New(t, ixgotest.Compile(t, `
		func visit(fn func())
		var ch=make(chan int)
		var n int
		func send(){visit(func(){ch<-42; n++})}
		func receive()int{return <-ch}
	`, x.Bindings{"visit": func(fn func()) { defer func() { stops++ }(); fn() }}))
	send, recv := ixgotest.Bind(t, i, "send"), ixgotest.Bind(t, i, "receive")
	if _, err := send.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	defer send.Cancel()
	if v := ixgotest.Call(t, recv); v.Int() != 42 {
		t.Fatal(v)
	}
	if stops != 0 {
		t.Fatal(stops)
	}
	if err := send.Cancel(); err != nil || stops != 1 {
		t.Fatal(err, stops)
	}
	if n, _ := i.Global("n"); n.Int() != 0 {
		t.Fatal(n)
	}
}

func TestChannelKeptWorkers(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		var ch=make(chan int)
		var n int
		func run(){go func(){ch<-42;n++}()}
		func receive()int{return <-ch}
		func ready()bool{select{case <-ch:return true;default:return false}}
	`, nil))
	run := ixgotest.Bind(t, i, "run")
	// Workers created after an abort belong to the new wait queues.
	i.Abort()
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	run.KeepWorkers = true
	ixgotest.Call(t, run)
	if _, err := run.Resume(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if v := ixgotest.Invoke(t, i, "receive"); v.Int() != 42 {
		t.Fatal(v)
	}
	if ixgotest.Invoke(t, i, "ready").Bool() {
		t.Fatal("completed worker send remained registered")
	}
	if n, _ := i.Global("n"); n.Int() != 0 || !run.WorkersPending() {
		t.Fatal(n)
	}
	if _, err := run.Resume(); err != nil || run.WorkersPending() {
		t.Fatal(err)
	}
	if n, _ := i.Global("n"); n.Int() != 1 {
		t.Fatal(n)
	}
}

func TestChannelQueueIsolation(t *testing.T) {
	p := ixgotest.Compile(t, `
		func receive(ch <-chan int)int{return <-ch}
		func choose(ch <-chan int)int{
			var off chan int
			select{case v:=<-ch:return v;case <-off:return -1}
		}
		func offer(ch chan<- int,n int)bool{
			select{case ch<-n:return true;default:return false}
		}
	`, nil)
	i := ixgotest.New(t, p)
	first, second := ixgotest.Bind(t, i, "receive"), ixgotest.Bind(t, i, "receive")
	canceled, last := ixgotest.Bind(t, i, "receive"), ixgotest.Bind(t, i, "choose")
	ch := x.Chan(make(chan int))
	for _, f := range []*x.Func{first, second, canceled, last} {
		if _, err := f.Call(ch); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	if ixgotest.Run(t, p, "offer", ch, x.Int(99)).Bool() {
		t.Fatal("instance intercepted another instance's waiter")
	}
	// Retry the middle, front and tail, leaving canceled, last, second, first.
	for _, f := range []*x.Func{second, first, first} {
		if _, err := f.Resume(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	if err := canceled.Cancel(); err != nil {
		t.Fatal(err)
	}
	send := ixgotest.Bind(t, i, "offer")
	for n := 1; n <= 3; n++ {
		if !ixgotest.Call(t, send, ch, x.Int(n)).Bool() {
			t.Fatal("missed pending receiver", n)
		}
	}
	if ixgotest.Call(t, send, ch, x.Int(99)).Bool() {
		t.Fatal("stale receiver")
	}
	for j, f := range []*x.Func{first, second, last} {
		if v, err := f.Resume(); err != nil || v.Int() != 3-j {
			t.Fatal(j, v, err)
		}
	}
}

func TestChannelReceiveRetry(t *testing.T) {
	p := ixgotest.Compile(t, `
		func receive(ch <-chan int) int {
			v,ok:=<-ch
			if !ok{return -1}
			return v
		}
	`, nil)
	synctest.Test(t, func(t *testing.T) {
		for _, want := range []int{42, -1} {
			var steps uint64
			for _, debug := range []bool{true, false} {
				i := ixgotest.New(t, p)
				if debug {
					i.SetDebug(func(x.DebugInfo) { steps++ })
				}
				var stats x.ExecutionStats
				i.SetExecutionStats(&stats)
				ch := make(chan int)
				f := ixgotest.Bind(t, i, "receive")
				if _, err := f.Call(x.Chan(ch)); err != x.ErrWouldBlock {
					t.Fatal(err)
				}
				// Both the failed retry and the eventual receive cost one unit.
				f.Budget = 1
				units := stats.Units
				if _, err := f.Resume(); err != x.ErrWouldBlock || stats.Units != units+1 {
					t.Fatal(err, stats)
				}
				if want == -1 {
					close(ch)
				} else {
					go func() { ch <- want }()
					synctest.Wait()
				}
				if _, err := f.Resume(); err != x.ErrBudget || stats.Units != units+2 {
					t.Fatal(err, stats)
				}
				f.Budget = 100
				if v, err := f.Resume(); err != nil || v.Int() != want || stats.Units != steps {
					t.Fatalf("debug=%t: %v, %v, %d units, want %d and %d units", debug, v, err, stats.Units, want, steps)
				}
			}
		}
	})
}

func TestParkedSelectAliases(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		var ch = make(chan int)
		func offer() int {
			var out chan<- int = ch
			select {
			case ch <- 1: return 1
			case <-ch: panic("wrong direction")
			case out <- 2: return 2
			}
		}
		func take() int { return <-ch }
	`, nil))
	offer, take := ixgotest.Bind(t, i, "offer"), ixgotest.Bind(t, i, "take")
	// Exercise the suspended side of the handoff. Both sends are ready
	// when take runs, and the selected case must match the payload.
	seen := 0
	for range 128 {
		if _, err := offer.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		got := ixgotest.Call(t, take).Int()
		if v, err := offer.Resume(); err != nil || v.Int() != got {
			t.Fatalf("sent %d, resumed with %v, %v", got, v, err)
		}
		seen |= got
	}
	if seen != 3 {
		t.Fatal("parked select favored one send", seen)
	}
}

func TestChannelWaiterRemoval(t *testing.T) {
	p := ixgotest.Compile(t, `
		var a,b = make(chan int),make(chan int)
		func wait() int { select {case v:=<-a: return v; case v:=<-b: return -v} }
		func left(v int) bool {select {case a<-v:return true; default:return false}}
		func right(v int) bool {select {case b<-v:return true; default:return false}}
	`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		wait := func() *x.Func {
			t.Helper()
			f := ixgotest.Bind(t, i, "wait")
			if _, err := f.Call(); err != x.ErrWouldBlock {
				t.Fatal(err)
			}
			return f
		}
		stale := wait()
		i.Abort()
		if err := i.RunInit(); err != nil {
			t.Fatal(err)
		}
		first, middle, last := wait(), wait(), wait()
		for _, f := range []*x.Func{stale, middle} {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		}
		// Completing one arm must also unlink the same task from the other.
		for _, name := range []string{"right", "left"} {
			if !ixgotest.Invoke(t, i, name, x.Int(42)).Bool() {
				t.Fatal("missing waiter", name)
			}
		}
		for _, name := range []string{"left", "right"} {
			if ixgotest.Invoke(t, i, name, x.Int(99)).Bool() {
				t.Fatal("stale waiter", name)
			}
		}
		if v, err := first.Resume(); err != nil || v.Int() != -42 {
			t.Fatal(v, err)
		}
		if v, err := last.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestChannelDroppedWaiter(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
		var ch=make(chan int)
		func receive() int {return <-ch}
		func offer() bool {select{case ch<-1:return true;default:return false}}
	`, nil))
	abandon := func() weak.Pointer[x.Func] {
		f := ixgotest.Bind(t, i, "receive")
		if _, err := f.Call(); err != x.ErrWouldBlock {
			t.Fatal(err)
		}
		return weak.Make(f)
	}
	first := abandon()
	// Dropped handles may occupy the front of a line until the next offer.
	next := ixgotest.Bind(t, i, "receive")
	if _, err := next.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	runtime.GC()
	if first.Value() != nil {
		t.Fatal("queue retained an abandoned handle")
	}
	if !ixgotest.Invoke(t, i, "offer").Bool() {
		t.Fatal("lost live waiter")
	}
	if v, err := next.Resume(); err != nil || v.Int() != 1 {
		t.Fatal(v, err)
	}
}

// Busy measures retry cost while one task makes progress. Drain also
// exercises repeated handoffs as the queue shrinks.
func BenchmarkChannelWaiters(b *testing.B) {
	p := ixgotest.Compile(b, `
		func run(n int, drain bool) int {
			ch:=make(chan int)
			for range n {go func(){<-ch}()}
			if drain {
				for range n {ch<-1}
				return n
			}
			s:=0
			for i:=range 2000 {s+=i}
			return s
		}`, nil)
	for _, n := range []int{100, 200, 400, 800} {
		for _, mode := range []string{"busy", "drain"} {
			b.Run(mode+"/"+strconv.Itoa(n), func(b *testing.B) {
				f := ixgotest.Func(b, p, "run")
				want := 1999000
				if mode == "drain" {
					want = n
				}
				args := []x.Value{x.Int(n), x.Bool(mode == "drain")}
				b.ReportAllocs()
				for b.Loop() {
					if v, err := f.Call(args...); err != nil || v.Int() != want {
						b.Fatal(v, err)
					}
				}
			})
		}
	}
}
