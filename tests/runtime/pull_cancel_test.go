package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A producer may be suspended inside a host and a Once long after its
// consumer got the result. Discard releases both without running script defers.
func TestCancelLocalPull(t *testing.T) {
	entered, closed := 0, 0
	b := x.Bindings{
		"pause": x.Yield{},
		"visit": func(cb func()) { entered++; defer func() { closed++ }(); cb() },
	}
	p := ixgotest.Compile(t, `import ("iter"; "sync")
 var once sync.Once
 var ran int
 func seq(y func(int)bool) {
  defer func(){ ran++ }()
  once.Do(func(){ visit(func(){ y(3) }) })
 }
 func local() { next,stop:=iter.Pull(seq); defer stop(); next(); pause() }
 func declared() {var next,stop=iter.Pull(seq); defer (stop)(); (next)(); pause()}
 func nested() {
  next,stop:=iter.Pull2[int,int](func(y func(int,int)bool){
   inner,end:=iter.Pull(seq); defer end()
   n,_:=inner()
   visit(func(){ y(n,n) })
  })
  defer stop(); next(); pause()
 }
 func worker() { go nested(); select{} }
 func check() int { once.Do(func(){ran++}); return ran }
 `, b)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		for name, want := range map[string]int{"local": 1, "declared": 1, "nested": 2, "worker": 2} {
			t.Run(name, func(t *testing.T) {
				for range 3 {
					entered, closed = 0, 0
					i := ixgotest.New(t, q)
					f := ixgotest.Bind(t, i, name)
					if _, err := f.Call(); err != x.ErrYield {
						t.Fatal(err)
					}
					if err := f.Cancel(); err != nil {
						t.Fatal(err)
					}
					if entered != want || closed != want {
						t.Fatalf("entered %d, closed %d, want %d", entered, closed, want)
					}
					if v, err := i.CallOnce("check"); err != nil || v.Int() != 0 {
						t.Fatal(v, err)
					}
				}
			})
		}
	}
}

// Interrupt before, during and after the deferred stop, including the gap
// between entering the stop closure and transferring to the producer.
func TestPullCancelEveryBudget(t *testing.T) {
	open := 0
	b := x.Bindings{"visit": func(cb func()) { open++; defer func() { open-- }(); cb() }}
	p := ixgotest.Compile(t, `import "iter"
 func run() {
  next,stop:=iter.Pull(func(y func(int)bool){visit(func(){y(1)})})
  defer stop()
  next()
 }`, b)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		f := ixgotest.Func(t, q, "run")
		for budget := 1; ; budget++ {
			f.Budget = budget
			_, err := f.Call()
			if err == x.ErrBudget {
				if err := f.Cancel(); err != nil {
					t.Fatal(err)
				}
			}
			if (err != nil && err != x.ErrBudget) || budget > 1000 {
				t.Fatalf("budget %d: %v", budget, err)
			}
			if open != 0 {
				t.Fatalf("budget %d left %d hosts open", budget, open)
			}
			if err == nil {
				break
			}
		}
	}
}

func TestPullEscapesCancel(t *testing.T) {
	b := x.Bindings{"pause": x.Yield{}}
	p := ixgotest.Compile(t, `import "iter"
 var later func()(int,bool)
 func seq(y func(int)bool) { if y(1){y(2)} }
 var next,stop=iter.Pull(seq)
 func global() {defer stop(); next(); later=next; pause()}
 func saved() {next,stop:=iter.Pull(seq); defer stop(); next(); later=next; pause()}
 func captured() {next,stop:=iter.Pull(seq); defer stop(); next(); later=func()(int,bool){return next()}; pause()}
 func check() int {v,_:=later(); later(); return v}
 `, b)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		for _, name := range []string{"global", "saved", "captured"} {
			i := ixgotest.New(t, q)
			if _, err := i.CallOnce(name); err != x.ErrYield {
				t.Fatal(err)
			}
			if n := ixgotest.Invoke(t, i, "check").Int(); n != 2 {
				t.Errorf("%s: next returned %d", name, n)
			}
		}
	}
}
