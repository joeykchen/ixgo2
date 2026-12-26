package stdlib_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTimedCall(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "time"
	func run()bool{
		start:=time.Now()
		if start.IsZero()||start.UnixNano()<=0||!start.Add(time.Second).After(start){return false}
		ch:=make(chan time.Time)
		go func(){
			time.Sleep(2*time.Millisecond)
			ch <- <-time.After(time.Millisecond)
		}()
		select{
		case value,ok:= <-ch:
			return ok&&value.Sub(start)>=2*time.Millisecond
		case <-time.After(time.Hour):
			return false
		}
	}
	func once()bool{
		ch:=time.After(2*time.Millisecond)
		t,ok:=<-ch
		if !ok||t.IsZero(){return false}
		select{ case <-ch:return false; default:return true }
	}
	func ready()bool{
		tick:=<-time.After(0)
		select{case t:=<-time.After(-1):return !t.Before(tick);case <-time.After(time.Hour):return false}
	}
	func periodic()bool{
		if time.Tick(0)!=nil || time.Tick(-1)!=nil { return false }
		ch:=time.Tick(time.Millisecond)
		first:=<-ch
		select{
		case next:=<-ch: return !first.IsZero() && next.After(first)
		case <-time.After(time.Hour): return false
		}
	}
	func fire()bool{
		start:=time.Now()
		t:=time.NewTimer(2*time.Millisecond)
		defer t.Stop()
		var stamp time.Time
		select{
		case stamp=<-t.C:
		case <-time.After(time.Hour):return false
		}
		if stamp.IsZero()||stamp.Sub(start)<2*time.Millisecond||t.Stop(){return false}
		select{
		case <-t.C:return false
		default:return true
		}
	}
	`, nil)
	checkTimedCall(t, p)
	checkTimedCall(t, ixgotest.RoundTrip(t, p))
}

func checkTimedCall(t *testing.T, p *x.Program) {
	t.Helper()
	for _, budget := range []int{1, 11, x.DefaultBudget} {
		for _, name := range []string{"run", "once", "ready", "fire", "periodic"} {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			f := ixgotest.Func(t, p, name)
			f.Budget = budget
			start := time.Now()
			v, err := f.CallContext(ctx)
			for n := 0; n < 1000 && errors.Is(err, x.ErrBudget); n++ {
				v, err = f.ResumeContext(ctx)
			}
			cancel()
			if err != nil || !v.Bool() || name != "ready" && time.Since(start) < time.Millisecond {
				t.Fatalf("%s budget=%d got %v, %v", name, budget, v, err)
			}
		}
	}
}

func TestCallContextCancellation(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "time"
	var done int
	func wait(op int)int{
		switch op{
		case 1: <-time.After(time.Hour)
		case 2: ch:=make(chan bool); go func(){time.Sleep(time.Hour);ch<-true}(); <-ch
		case 3: for{}
		case 4: select{}
		case 5: <-time.Tick(time.Hour)
		}
		done++
		return done
	}
	`, nil)
	f := ixgotest.Func(t, p, "wait")
	f.Budget = 1 << 30
	for _, op := range []int{1, 2, 3, 4, 5} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		_, err := f.CallContext(ctx, x.Int(op))
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("op %d got %v", op, err)
		}
		if _, err := f.Resume(); err != x.ErrIdle {
			t.Fatal(err)
		}
	}
	if _, err := f.Call(x.Int(2)); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.ResumeContext(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := f.CallContext(ctx, x.Int(0)); err != context.Canceled {
		t.Fatal(err)
	}
	if v, err := f.Call(x.Int(0)); err != nil || v.Int() != 1 {
		t.Fatal(v, err)
	}
}

func TestWaitHostChannel(t *testing.T) {
	p := ixgotest.Compile(t, `
	var ch=make(chan int)
	func recv()int{v,ok:=<-ch;if !ok{return -1};return v}
	func send()(panicked bool){defer func(){panicked=recover()!=nil}();ch<-2;return}
	`, nil)
	i := ixgotest.New(t, p)
	raw, _ := i.Global("ch")
	ch := raw.Interface().(chan int)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	time.AfterFunc(time.Millisecond, func() {
		select {
		case ch <- 5:
		case <-ctx.Done():
		}
	})
	if v, err := ixgotest.Bind(t, i, "recv").CallContext(ctx); err != nil || v.Int() != 5 {
		t.Fatal(v, err)
	}
	close(ch)
	if v, err := ixgotest.Bind(t, i, "send").CallContext(ctx); err != nil || !v.Bool() {
		t.Fatal(v, err)
	}
	if v, err := ixgotest.Bind(t, i, "recv").CallContext(ctx); err != nil || v.Int() != -1 {
		t.Fatal(v, err)
	}
}

func TestTimerStop(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "time"
    var timer *time.Timer
    func start(){
        timer=time.NewTimer(time.Hour)
        defer timer.Stop()
    }
    func stop()bool{return timer.Stop()}
    func wait(){
        timer=time.NewTimer(time.Hour)
        defer timer.Stop()
        <-timer.C
    }
    func zero()(ok bool){
        defer func(){ok=recover()!=nil}()
        var t time.Timer
        return t.Stop()
    }
    func twice()bool{
        t:=time.NewTimer(time.Hour)
        stop:=t.Stop
        c:=t.C
        t.C=nil
        if !stop()||t.Stop(){return false}
        select{case <-c:return false;default:return true}
    }`, nil)
	i := ixgotest.New(t, p)
	ixgotest.Invoke(t, i, "start")
	stop := ixgotest.Bind(t, i, "stop")
	if ixgotest.Call(t, stop).Bool() || !ixgotest.Invoke(t, i, "twice").Bool() || !ixgotest.Invoke(t, i, "zero").Bool() {
		t.Fatal("incorrect deferred, repeated or uninitialized Stop")
	}
	// Cancellation drops local frames without running defers. An escaped
	// timer retains its identity and can still be stopped by another call.
	wait := ixgotest.Bind(t, i, "wait")
	if _, err := wait.Call(); err != x.ErrWouldBlock {
		t.Fatal(err)
	}
	if err := wait.Cancel(); err != nil {
		t.Fatal(err)
	}
	if !ixgotest.Call(t, stop).Bool() || ixgotest.Call(t, stop).Bool() {
		t.Fatal("invalid timer after Cancel")
	}
}
