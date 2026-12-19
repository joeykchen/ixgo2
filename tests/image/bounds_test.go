package image_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func checkBoundsPanic(t *testing.T, err error, want string) {
	t.Helper()
	var fault *x.PanicError
	if !errors.As(err, &fault) || fault.Message() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestImageBounds(t *testing.T) {
	p := ixgotest.Compile(t, `
 var a [3]int
 func Array(n uint)int{return len(a[:n])}
 func Signed(n int)int{return len(a[:n])}
 func Slice(lo,hi,m uint)int {s:=make([]int,2,4);return cap(s[lo:hi:m])}
 func Index(n uint)int{return int("abc"[n])}
 func Text(n uint)int{return len("abc"[n:])}
 func Prefix(h,m int)int {var a [4]int;return cap(a[:h:m])}
 func Local(l,h,m int)int {a:=[4]int{42};return cap(a[l:h:m])}
 func Write(n uint)(v int){
  var s []int
  bump:=func()int{v++;return 1}
  defer func(){if recover()==nil {v=0}}()
  s[n]=bump()
  return
 }
 `, nil)
	i := ^uint(0)
	var a [3]int
	s := make([]int, 2, 4)
	cases := []struct {
		name   string
		args   []x.Value
		native func() int
	}{
		{"Index", []x.Value{x.Uint(i)}, func() int { return int("abc"[i]) }},
		{"Text", []x.Value{x.Uint(i)}, func() int { return len("abc"[i:]) }},
		{"Array", []x.Value{x.Uint(i)}, func() int { return len(a[:i]) }},
		{"Array", []x.Value{x.Uint(4)}, func() int { n := 4; return len(a[:n]) }},
		{"Signed", []x.Value{x.Int(-1)}, func() int { n := -1; return len(a[:n]) }},
		{"Signed", []x.Value{x.Int(4)}, func() int { n := 4; return len(a[:n]) }},
		{"Slice", []x.Value{x.Uint(i), x.Uint(1), x.Uint(3)}, func() int { return cap(s[i:1:3]) }},
		{"Slice", []x.Value{x.Uint(i), x.Uint(i), x.Uint(3)}, func() int { return cap(s[i:i:3]) }},
		{"Slice", []x.Value{x.Uint(i), x.Uint(i), x.Uint(i)}, func() int { return cap(s[i:i:i]) }},
		{"Slice", []x.Value{x.Uint(1), x.Uint(3), x.Uint(4)}, func() int { return cap(s[1:3:4]) }},
	}
	for generation := range 3 {
		if generation != 0 {
			p = ixgotest.RoundTrip(t, p)
		}
		inst := ixgotest.New(t, p)
		for _, tc := range cases {
			var result int
			var panicValue any
			func() { defer func() { panicValue = recover() }(); result = tc.native() }()
			f := ixgotest.Bind(t, inst, tc.name)
			value, err := f.Call(tc.args...)
			if panicValue != nil {
				checkBoundsPanic(t, err, fmt.Sprint(panicValue))
			} else if err != nil || value.Int() != result {
				t.Fatal(tc.name, err, value, result)
			}
		}
		if ixgotest.Invoke(t, inst, "Write", x.Uint(i)).Int() != 1 {
			t.Fatal("bounds check skipped RHS")
		}
		prefix, local := ixgotest.Bind(t, inst, "Prefix"), ixgotest.Bind(t, inst, "Local")
		if ixgotest.Call(t, prefix, x.Int(1), x.Int(3)).Int() != 3 || ixgotest.Call(t, local, x.Int(1), x.Int(2), x.Int(4)).Int() != 3 {
			t.Fatal("bad capacity")
		}
		for _, tc := range []struct {
			m       int
			message string
		}{
			{-1, "runtime error: makeslice: cap out of range"}, {5, "reflect.Value.Slice3: slice index out of bounds"},
		} {
			_, a := prefix.Call(x.Int(1), x.Int(tc.m))
			_, b := local.Call(x.Int(1), x.Int(2), x.Int(tc.m))
			checkBoundsPanic(t, a, tc.message)
			checkBoundsPanic(t, b, tc.message)
		}
	}
}
