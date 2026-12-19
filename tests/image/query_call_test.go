package image_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageLibraryQueries(t *testing.T) {
	p := ixgotest.Compile(t, ` import ("go/constant"; "runtime")
 func Run(n int) int {
  var stats runtime.MemStats
  read:=runtime.ReadMemStats
  read(&stats)
  if stats.TotalAlloc==0 || stats.Mallocs < stats.Frees { return -1 }
  x, ok := constant.Int64Val(constant.MakeInt64(int64(n)))
  if !ok { return -2 }
  return int(x)
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		f := ixgotest.Func(t, p, "Run")
		for _, n := range []int{42, -27} {
			if got := ixgotest.Call(t, f, x.Int(n)).Int(); got != n {
				t.Fatal(got, n)
			}
		}
	}
}

func TestImageMethodQueries(t *testing.T) {
	p := ixgotest.Compile(t, `import ("io/fs";"go/constant")
 type Info struct{fs.FileMode}
 type ErrorLike interface{ Error()string }
 func run()bool{
    a:=Info{fs.FileMode(0755)}
    isdir:=a.IsDir
    if isdir() || a.Perm()!=0755 || a.Type()!=0 || !a.IsRegular(){return false}
    c:=constant.MakeInt64(42)
    return c.Kind()==constant.Int&&c.ExactString()=="42"&&c.String()=="42"
 }
 func msg(x error)string{var e ErrorLike=x;return x.Error()+e.Error()}`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		i := ixgotest.New(t, p)
		if !ixgotest.Invoke(t, i, "run").Bool() {
			t.Error("method result")
		}
		if got := ixgotest.Invoke(t, i, "msg", x.Error(errors.New("x"))).Text(); got != "xx" {
			t.Error(got)
		}
	}
}
