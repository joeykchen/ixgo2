package stdlib_test

import (
	"context"
	"testing"

	"github.com/joeykchen/ixgo2/compat/abi"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLibraryCancelAtEveryBudget(t *testing.T) {
	bindings := abi.Bindings()
	p := ixgotest.Compile(t, `import ("os";"sync";"github.com/goplus/ixgo/x/abi")
	var m sync.Map
	var pool sync.Pool
	var once sync.Once
	var calls int
	func env() bool { return os.Getenv("x") == "" }
	func table() bool { _,ok:=m.Load(1); return !ok }
	func spare() bool { return pool.Get()==nil }
	func first() bool { once.Do(func(){calls++}); return calls<=1 }
	func typ() bool { return abi.TypeFor[int]().Kind()==abi.Int }
	`, bindings)
	for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		for _, name := range []string{"env", "table", "spare", "first", "typ"} {
			for n := 1; ; n++ {
				if n > 1000 {
					t.Fatalf("%s never completed", name)
				}
				i := ixgotest.New(t, program)
				f := ixgotest.Bind(t, i, name)
				f.Budget = n
				v, err := f.Call()
				if err == nil && v.Bool() {
					break
				}
				if err != x.ErrBudget {
					t.Fatalf("%s budget %d: %v, %v", name, n, v, err)
				}
				if err := f.Cancel(); err != nil {
					t.Fatal(err)
				}
				f.Budget = x.DefaultBudget
				for _, retry := range []*x.Func{f, ixgotest.Bind(t, i, name)} {
					if v, err := retry.Call(); err != nil || !v.Bool() {
						t.Fatalf("%s after cancel at %d: %v, %v", name, n, v, err)
					}
				}
			}
		}
	}
}

func TestLibraryCleanupOnRootReturn(t *testing.T) {
	p := ixgotest.Compile(t, `import ("os";"runtime")
	func start(){ go func(){for range 2 { os.Getenv("abc") }}(); runtime.Gosched() }
	func read() string { return os.Getenv("abc") }
	`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		ixgotest.Invoke(t, i, "start")
		if val := ixgotest.Invoke(t, i, "read").Text(); val != "" {
			t.Fatal(val)
		}
	}
}

func BenchmarkLibraryRead(b *testing.B) {
	p := ixgotest.Compile(b, `import ("os"; "sync")
	var m sync.Map
	func env() string { return os.Getenv("abc") }
	func table() bool { _,ok:=m.Load("abc");return ok }`, nil)
	for _, name := range []string{"env", "table"} {
		b.Run(name, func(b *testing.B) {
			f := ixgotest.Func(b, p, name)
			ixgotest.Call(b, f)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.Call(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestOnceInterrupted(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync"
	var once sync.Once
	var mu sync.Mutex
	var calls int
	var ready = make(chan bool)
	func task(){ once.Do(func(){
		calls++
		mu.Lock()
		defer mu.Unlock()
		close(ready)
		select{}
	}) }
	func start(){ go task(); <-ready }
	func check() bool {
		once.Do(func(){calls+=10})
		return calls==1 && !mu.TryLock()
	}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, mode := range []string{"cancel", "context", "abort", "return", "workers"} {
			t.Run(mode, func(t *testing.T) {
				i := ixgotest.New(t, program)
				owner := ixgotest.Bind(t, i, "task")
				waiter := ixgotest.Bind(t, i, "check")
				if mode == "return" || mode == "workers" {
					owner = ixgotest.Bind(t, i, "start")
					owner.KeepWorkers = mode == "workers"
					ixgotest.Call(t, owner)
					if owner.WorkersPending() != owner.KeepWorkers {
						t.Fatal("worker state")
					}
				} else if _, err := owner.Call(); err != x.ErrWouldBlock {
					t.Fatal(err)
				}
				if mode == "return" {
					if !ixgotest.Call(t, waiter).Bool() {
						t.Fatal("user state changed")
					}
					return
				}
				if _, err := waiter.Call(); err != x.ErrWouldBlock {
					t.Fatalf("waiter: %v", err)
				}
				switch mode {
				case "context":
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					if _, err := owner.ResumeContext(ctx); err != context.Canceled {
						t.Fatal(err)
					}
				case "abort":
					i.Abort()
					if err := i.RunInit(); err != nil {
						t.Fatal(err)
					}
					if !ixgotest.Invoke(t, i, "check").Bool() {
						t.Fatal("stale owner")
					}
					for _, stale := range []*x.Func{owner, waiter} {
						if _, err := stale.Resume(); err != nil {
							t.Fatal(err)
						}
					}
					return
				default:
					if err := owner.Cancel(); err != nil {
						t.Fatal(err)
					}
				}
				if v, err := waiter.Resume(); err != nil || !v.Bool() {
					t.Fatalf("waiter: %v, %v", v, err)
				}
			})
		}
	}
}

func TestGuardUnwindAndReentry(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync"
	var m sync.Map
	func invalid(){defer func(){recover()}();m.Load([]int{1})}
	func run() bool {
		m.Store(1,42)
		invalid()
		var p sync.Pool
		p.New=func()any{p.Put(1);return 2}
		v,ok:=m.Load(1)
		return ok && v.(int)==42 && p.Get().(int)==2 && p.Get().(int)==1
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestLibraryWaiterRetries(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync"
	var m sync.Map
	func write() { m.Store("k",42) }
	func read() bool { v,ok:=m.Load("k");return ok && v.(int)==42 }`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		writer := ixgotest.Bind(t, i, "write")
		reader := ixgotest.Bind(t, i, "read")
		writer.Budget = 1
		_, err := writer.Call()
		for ; err == x.ErrBudget; _, err = writer.Resume() {
			if _, e := reader.Call(); e == x.ErrWouldBlock {
				break
			} else if e != nil {
				t.Fatal(e)
			}
		}
		if err != x.ErrBudget {
			t.Fatalf("no contention: %v", err)
		}
		writer.Budget = x.DefaultBudget
		if _, err := writer.Resume(); err != nil {
			t.Fatal(err)
		}
		if v, err := reader.Resume(); err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}
