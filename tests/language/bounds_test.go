package language_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestUnsignedBounds(t *testing.T) {
	a := make([]int, 2, 4)
	var b [3]int
	s := "abc"
	i := ^uint(0)
	for _, tt := range []struct {
		expr   string
		native func()
	}{
		{"_=s[i]", func() { _ = s[i] }},
		{"_=a[i]", func() { _ = a[i] }},
		{"_=b[i]", func() { _ = b[i] }},
		{"_=(&b)[i]", func() { _ = (&b)[i] }},
		{"_=&b[i]", func() { _ = &b[i] }},
		{"a[i]++", func() { a[i]++ }},
		{"b[i]=0", func() { b[i] = 0 }},
		{"_=a[:i]", func() { _ = a[:i] }},
		{"_=b[:i]", func() { _ = b[:i] }},
		{"_=s[:i]", func() { _ = s[:i] }},
		{"_=a[i:0]", func() { _ = a[i:0] }},
		{"_=s[i:]", func() { _ = s[i:] }},
		{"_=a[:0:i]", func() { _ = a[:0:i] }},
		{"_=a[:i:3]", func() { _ = a[:i:3] }},
		{"_=a[i:1:3]", func() { _ = a[i:1:3] }},
		{"_=a[i:i:i]", func() { _ = a[i:i:i] }},
	} {
		p := ixgotest.Compile(t, `var a=make([]int,2,4);var b [3]int; var s="abc"
        func run(i uint)(msg string){
            defer func(){msg=recover().(error).Error()}()
            `+tt.expr+`
            return
        }`, nil)
		var want string
		func() { defer func() { want = fmt.Sprint(recover()) }(); tt.native() }()
		f := ixgotest.Func(t, p, "run")
		if got := ixgotest.Call(t, f, x.Uint(i)).Text(); got != want {
			t.Errorf("%s got %q, native %q", tt.expr, got, want)
		}
	}
}

func TestUnsignedIndexRHS(t *testing.T) {
	p := ixgotest.Compile(t, `
 var touched bool
 func value()int{touched=true;return 1}
 func run()(ok bool){
    defer func(){ok=recover()!=nil&&touched}()
    a:=[]int{0}
    i:=^uint64(0)
    a[i]=value()
    return
 }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("bounds check moved before right-hand side")
	}
}

// The compiler must freeze the operands without taking a nested address
// before its turn to write. A pointer read on the left is itself an operand.
func TestNestedAssignmentOrder(t *testing.T) {
	const types = `
	type Inner struct{ N int }
	type Row struct{ Inner; A [2]int }
	`
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"slice", "var a []Inner; x,a[2].N=7,1", 7},
		{"array", "var a [1]Inner; i:=2; x,a[i].N=7,1", 7},
		{"promoted", "var r *Row; x,r.N=7,1", 7},
		{"field", "var r *Row; x,r.Inner.N=7,1", 7},
		{"pointerOperand", "var a []*Inner; x,a[2].N=7,1", 0},
		{"rhs", "var a []Row; a[0].A[1]=func()int{x=3;return 1}()", 3},
		{"compound", "var a []Row; a[0].N+=func()int{x=3;return 1}()", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, types+`
				func run()(x int){
					defer func(){if recover()==nil{x=-1}}()
					`+tc.body+`
					return
				}`, nil)
			ixgotest.CheckRoundTrip(t, p, tc.want)
		})
	}
	t.Run("freeze", func(t *testing.T) {
		p := ixgotest.Compile(t, types+`
			func run() bool {
				a:=[]Row{{},{}}
				old:=a
				i,log:=0,0
				step:=func(n int)int{log=log*10+n;return i}
				i,a,a[step(1)].A[step(2)],a[i].N=1,nil,step(3)+4,5
				return i==1 && a==nil && log==123 && old[0].A[0]==4 && old[0].N==5
			}`, nil)
		ixgotest.CheckRoundTrip(t, p, true)
	})
}

func TestArrayIndexOrder(t *testing.T) {
	for _, expr := range []string{"p[index()]", "&p[index()]", "p[index():]"} {
		t.Run(expr, func(t *testing.T) {
			p := ixgotest.Compile(t, `
				var calls int
				func index() int { calls++; return 0 }
				func run() (ok bool) {
					defer func() { ok = recover() != nil && calls == 1 }()
					var p *[1]int
					_ = `+expr+`
					return
				}`, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}
