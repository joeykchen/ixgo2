package stdlib_test

import (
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
