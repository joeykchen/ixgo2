package image_test

import (
	"bytes"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestMissingProgram(t *testing.T) {
	const want = "ixgo2: no compiled program"
	for _, p := range []*x.Program{nil, {}} {
		if p.HasFunction("main") {
			t.Fatal("found main without a compiled program")
		}
		if data, err := x.MarshalBytecode(p); data != nil || err == nil || err.Error() != want {
			t.Errorf("MarshalBytecode(%p) = %v, %v", p, data, err)
		}
		if data, err := x.MarshalEntryPoints(p, "main"); data != nil || err == nil || err.Error() != want {
			t.Errorf("MarshalEntryPoints(%p) = %v, %v", p, data, err)
		}
		for _, names := range [][]string{nil, {"main"}} {
			if tmpl, err := x.NewTemplate(p, names...); tmpl != nil || err == nil || err.Error() != want {
				t.Errorf("NewTemplate(%p, %v) = %v, %v", p, names, tmpl, err)
			}
		}
	}
}

func TestProgramImage(t *testing.T) {
	p := ixgotest.Compile(t, `// This comment is not executable.
 var n=40
 func init(){n++}
 func next() int { n++;return n }
 func fib(n int)int{ if n<=1{return n};return fib(n-1)+fib(n-2) }
 func bump(x int)func()int{return func()int{x++;return x}}
 `, nil)
	if bytes.Contains(ixgotest.Marshal(t, p), []byte("This comment is not executable")) {
		t.Fatal("stored source")
	}
	for range 3 {
		p = ixgotest.RoundTrip(t, p)
		a, b := ixgotest.New(t, p), ixgotest.New(t, p)
		for j, i := range []*x.Instance{a, a, b, a, b} {
			if n := ixgotest.Invoke(t, i, "next").Int(); n != []int{42, 43, 42, 44, 43}[j] {
				t.Fatal(n)
			}
		}
		if n := ixgotest.Invoke(t, a, "fib", x.Int(12)).Int(); n != 144 {
			t.Fatal(n)
		}
		f := ixgotest.Invoke(t, a, "bump", x.Int(41)).Func()
		if ixgotest.Call(t, f).Int() != 42 || ixgotest.Call(t, f).Int() != 43 {
			t.Fatal("lost capture")
		}
	}
}

func TestImageIntegrity(t *testing.T) {
	p := ixgotest.Compile(t, "func Run() int { return 42 }", nil)
	data := ixgotest.Marshal(t, p)
	for _, n := range []int{0, 1, 4, len(data) / 2, len(data) - 1} {
		if got, e := x.LoadBytecode(data[:n]); got != nil || e == nil {
			t.Fatal(n)
		}
		data[n] ^= 1
		if got, e := x.LoadBytecode(data); got != nil || e == nil {
			t.Fatal(n)
		}
		data[n] ^= 1
	}
}

func TestIndependentLoads(t *testing.T) {
	large := ixgotest.Marshal(t, ixgotest.Compile(t, "func helper(n int) int { return n+1 }; func Run() int { return helper(41) }", nil))
	small := ixgotest.Marshal(t, ixgotest.Compile(t, "func Run() int { return 7 }", nil))
	for range 4 {
		t.Run("reload", func(t *testing.T) {
			t.Parallel()
			a, err := x.LoadBytecode(large)
			if err != nil {
				t.Fatal(err)
			}
			b, err := x.LoadBytecode(small)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				p    *x.Program
				want int
			}{{a, 42}, {b, 7}} {
				if got := ixgotest.Invoke(t, ixgotest.New(t, tc.p), "Run").Int(); got != tc.want {
					t.Fatalf("result %d, want %d", got, tc.want)
				}
			}
		})
	}
}

func TestTemplateLinks(t *testing.T) {
	p := ixgotest.Compile(t, `
var n = seed()
func Next() int { n++; return n }
func Other() {}`, x.Bindings{"seed": func() int { panic("original host") }})
	if _, err := x.NewTemplate(p, "Missing"); err == nil {
		t.Fatal("accepted missing entry")
	}
	code, err := x.NewTemplate(p, "Next")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := code.Link(x.LoadOptions{}, x.Bindings{"seed": func() {}}); err == nil {
		t.Fatal("accepted wrong host signature")
	}
	for seed := range 4 {
		t.Run("link", func(t *testing.T) {
			t.Parallel()
			calls := 0
			q, err := code.Link(x.LoadOptions{}, x.Bindings{"seed": func() int { calls++; return seed }})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 0 || q.HasFunction("Other") {
				t.Fatal("ran initializer or retained unused entry")
			}
			if got := ixgotest.Invoke(t, ixgotest.New(t, q), "Next").Int(); got != seed+1 || calls != 1 {
				t.Fatalf("seed %d got %d, calls %d", seed, got, calls)
			}
		})
	}
}
