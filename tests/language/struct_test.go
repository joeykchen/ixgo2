package language_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRecords(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"copy", `type Point struct{X,Y int};func f(n int)int{x:=Point{n,2};y:=x;y.X+=5;return x.X+y.X+y.Y}`, 17},
		{"scalar", `type Score int;func (s Score) Double()int{return int(s)*2};func f(n int)int{return Score(n).Double()}`, 10},
		{"ptr", `type Cell struct{N int};func(c *Cell)Add(n int){c.N+=n};func f(n int)int{c:=Cell{N:2};c.Add(n);return c.N}`, 7},
		{"scalarPtr", `type S int;func (s *S) Up(){*s++};func f(n int)int{x:=S(n);x.Up();return int(x)}`, 6},
		{"globals", `type C struct{x int};var a C;func(c *C) Inc(){c.x++};func(c C) Bump()C{c.Inc();return c};func f(n int)int{a.Inc();b:=a.Bump(); b.x+=n;return a.x*10+b.x}`, 17},
		{"swap", `type C struct{x int};func f(n int)int{a,b:=C{n},C{x:2};a,b=b,a;a.x,b.x=b.x,a.x;return a.x*10+b.x}`, 52},
		{"literal", `type V struct {a string; b float64; flags []int};func f(n int)int{v:=V{b:1.5,a:"x",flags:[]int{1}};w:=v; w.flags[0]++; w.b*=2;return int(w.b)+v.flags[0]+len(v.a)}`, 6},
		{"keyed", `type R[T any] struct{X int; _ int; V T};func f(n int)int{next:=func()int{n++;return n};r:=R[any]{V:next(),X:next()};return 10*r.X+r.V.(int)}`, 76},
		{"receiverCopy", `type C struct{x int};func(c C)Add(n int)int{c.x+=n;return c.x};func f(n int)int{a:=C{2};return a.Add(n)+a.x}`, 9},
		{"recursive", `type C struct{x int};func(c *C) Inc(n int){if n>0{c.Inc(n-1);c.x++}};func f(n int)int{var a C;a.Inc(n);return a.x}`, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tc.src, nil), "f")
			if got := ixgotest.Call(t, f, x.Int(5)).Int(); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}

func TestRecordLimits(t *testing.T) {
	for _, src := range []string{
		`type C struct{x []struct{a [1<<28]int}};func f(){var v C;_=v}`,
		`func f(){x:="text";_= &x[0]}`,
	} {
		if _, err := compiler.Compile("script.go", "package main\n"+src, nil); err == nil {
			t.Fatalf("accepted unsupported script %s", src)
		}
	}
}

func TestScriptOnlyStructFunctions(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
type Small struct{ X int }
type Large struct{ X, Y int }
var state Large
func produce() Small { return Small{7} }
func store(v Large) { state = v }
var producer = produce
var consumer = store
func get() func() Small { return produce }
func set() func(Large) { return func(v Large) { state = v } }
func pair() (int, func() Small) { return 1, produce }
func nested() func() func(Large) { return set }
func internal() int {
    set()(Large{Y: 35})
    return get()().X + state.Y
}
`, nil))
	for _, name := range []string{"produce", "store"} {
		if _, err := inst.Bind(name); err == nil {
			t.Errorf("bound %s", name)
		}
	}
	for _, name := range []string{"state", "producer", "consumer"} {
		if _, ok := inst.Global(name); ok {
			t.Errorf("exposed global %s", name)
		}
	}
	for _, name := range []string{"get", "set", "pair"} {
		f := ixgotest.Bind(t, inst, name)
		for range 2 {
			if v, err := f.Call(); err == nil || !strings.Contains(err.Error(), "script-only") || v.Type() != "void" {
				t.Errorf("%s returned %v, %v", name, v, err)
			}
		}
	}
	nested := ixgotest.Invoke(t, inst, "nested").Func()
	if _, err := nested.Call(); err == nil {
		t.Error("exposed nested struct function")
	}
	if got := ixgotest.Invoke(t, inst, "internal").Int(); got != 42 {
		t.Fatalf("script call got %d, want 42", got)
	}
}

func TestRecordEquality(t *testing.T) {
	type entry struct {
		x, _ int
		a    [2]int
		v    any
	}
	a, b := entry{1, 2, [2]int{3, 4}, "ok"}, entry{1, 9, [2]int{3, 4}, "ok"}
	want := []bool{a == b, a != b}
	b.a[1]++
	want = append(want, a != b)
	a.v, b.v = []int{1}, []int{1}
	// A mismatching field skips the two non-comparable dynamic values.
	want = append(want, a != b)
	p := ixgotest.Compile(t, `
		type entry struct{x,_ int;a [2]int;v any}
		func run()[]bool{
			a,b:=entry{1,2,[2]int{3,4},"ok"},entry{1,9,[2]int{3,4},"ok"}
			trace:=[]bool{a==b,a!=b}
			b.a[1]++
			trace=append(trace,a!=b)
			a.v,b.v=[]int{1},[]int{1}
			return append(trace,a!=b)
		}
		func fail() bool {
			a:=entry{v:[]int{1}}
			return a==a
		}
	`, nil)
	i := ixgotest.New(t, p)
	if got := ixgotest.Invoke(t, i, "run").Bools(); !slices.Equal(got, want) {
		t.Fatalf("ixgo2 %v, Go %v", got, want)
	}
	if _, err := ixgotest.Bind(t, i, "fail").Call(); err == nil || !strings.Contains(err.Error(), "uncomparable") {
		t.Fatalf("comparison panic: %v", err)
	}
}

func TestNumericRecordEquality(t *testing.T) {
	p := ixgotest.Compile(t, `import "math"
 type Pair struct{ X float64; Y float32 }
 type Index struct{ I int8; J uint64 }
 type Mixed struct{ N int; _ float64; V any }
 func run()bool{
  var a,b [2]Pair
  a[0].X=math.Copysign(0,-1)
  if a!=b{return false}
  b[1].Y=1
  if a==b{return false}
  a[0].X=math.NaN()
  if a==a{return false}

  ids:=[2]Index{{-1,1<<63}}
  copy:=ids
  if ids!=copy{return false}
  copy[0].I++
  if ids==copy{return false}
  copy=ids
  copy[1].J++
  x:=any([]int{})
  return ids!=copy && Mixed{1,math.NaN(),nil}==Mixed{1,0,nil} &&
   [1]Mixed{{1,0,x}}!=[1]Mixed{{2,0,x}}
 }`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
