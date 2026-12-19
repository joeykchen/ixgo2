package runtime_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestAbort(t *testing.T) {
	var abort func()
	p := ixgotest.Compile(t, `
 var n int
 func stop()
 func run()int{ n++;stop();n++;return n }
 func read()int{return n}
 func pair()(int,bool){return 42,true}
 `, x.Bindings{"stop": func() { abort() }})
	i := ixgotest.New(t, p)
	abort = i.Abort
	pair := ixgotest.Bind(t, i, "pair")
	saved := ixgotest.Call(t, pair)
	fn := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "run")).(func() int)
	if n := fn(); n != 0 {
		t.Fatal(n)
	}
	i.Abort()
	if v, _ := i.Global("n"); v.Int() != 1 {
		t.Fatal("write after abort", v)
	}
	if n := fn(); n != 0 {
		t.Fatal(n)
	}
	if v := ixgotest.Call(t, pair); !reflect.DeepEqual(v.Interface(), []any{nil, nil}) {
		t.Fatal(v)
	}
	if !reflect.DeepEqual(saved.Interface(), []any{42, true}) {
		t.Fatal(saved)
	}
	if v := ixgotest.Invoke(t, i, "read"); len(v.Results()) != 1 || v.Interface() != nil {
		t.Fatal(v)
	}
	if v := ixgotest.Run(t, p, "read"); v.Int() != 0 {
		t.Fatal(v)
	}
}

func TestAbortSuspendedCallback(t *testing.T) {
	entered, finished := false, false
	p := ixgotest.Compile(t, `
 func visit(fn func())
 func run()int{ visit(func(){for{}});return 1 }
 `, x.Bindings{"visit": func(fn func()) {
		entered = true
		defer func() { finished = true }()
		fn()
		t.Error("continued abandoned host")
	}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 32
	if _, err := f.Call(); err != x.ErrBudget || !entered || finished {
		t.Fatal(err, entered, finished)
	}
	i.Abort()
	if v, err := f.Resume(); err != nil || v.Interface() != nil || !finished || len(f.Stack()) != 0 {
		t.Fatal(v, err, finished)
	}
	if _, err := f.Resume(); !errors.Is(err, x.ErrIdle) {
		t.Fatal(err)
	}
}

func TestAbortFromHost(t *testing.T) {
	for _, body := range []string{"select{}", "for{}", "go func(){for{}}();select{}"} {
		t.Run(body, func(t *testing.T) {
			ready := make(chan struct{})
			p := ixgotest.Compile(t, "func ready(); func run()int{ ready(); "+body+" }", x.Bindings{"ready": func() { close(ready) }})
			i := ixgotest.New(t, p)
			f := ixgotest.Bind(t, i, "run")
			f.Budget = 1 << 30
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			go func() {
				select {
				case <-ready:
					i.Abort()
				case <-ctx.Done():
				}
			}()
			if v, err := f.CallContext(ctx); err != nil || v.Interface() != nil || len(f.Stack()) != 0 {
				t.Fatal(v, err)
			}
		})
	}
}

// Resetting an abort while a host function is blocked would let the
// interrupted script execute its next statement.
func TestAbortWhileInHost(t *testing.T) {
	entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var nested *x.Func
	i := ixgotest.New(t, ixgotest.Compile(t, `
		var n int
		func hold(func())
		func main(){n++}
		func read()int{return n}
		func run(){hold(func(){}); n++}
	`, x.Bindings{"hold": func(cb func()) {
		// A parked host can reenter another function synchronously.
		cb()
		if v, err := nested.Call(); err != nil || v.Int() != 0 {
			t.Error(v, err)
		}
		close(entered)
		<-resume
	}}))
	nested = ixgotest.Bind(t, i, "read")
	f := ixgotest.Bind(t, i, "run")
	go func() {
		defer close(done)
		if _, err := f.Call(); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("call ended before reaching host")
	}
	i.Abort()
	if code, err := i.RunMain(); code != 2 || err != x.ErrBusy {
		t.Errorf("RunMain returned %d, %v", code, err)
	}
	if err := i.RunInit(); err != x.ErrBusy {
		t.Errorf("RunInit returned %v", err)
	}
	if _, err := f.Call(); err != x.ErrBusy {
		t.Errorf("Call returned %v", err)
	}
	if _, err := f.Resume(); err != x.ErrBusy {
		t.Errorf("Resume returned %v", err)
	}
	if err := f.Cancel(); err != x.ErrBusy {
		t.Errorf("Cancel returned %v", err)
	}
	if err := f.Release(); err != x.ErrBusy {
		t.Errorf("Release returned %v", err)
	}
	close(resume)
	<-done
	if n, _ := i.Global("n"); n.Int() != 0 {
		t.Fatal("executed after abort", n)
	}
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	if code, err := i.RunMain(); code != 0 || err != nil {
		t.Fatal(code, err)
	}
}
