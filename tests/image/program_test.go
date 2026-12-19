package image_test

import (
	"bytes"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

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
