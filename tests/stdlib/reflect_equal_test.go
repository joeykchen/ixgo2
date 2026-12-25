package stdlib_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectValueComparison(t *testing.T) {
	for name, src := range map[string]string{
		"pointer": `type Node struct{ next *Node; N int }
func run()string{
	a,b:=new(Node),new(Node)
	a.next,b.next=a,b
	if !reflect.DeepEqual(a,b) || reflect.ValueOf(a).Equal(reflect.ValueOf(b)){return "cycle"}
	b.N++
	if !reflect.DeepEqual(a,b) && reflect.Indirect(reflect.ValueOf(b)).Field(1).Int()==1{return "ok"}
	return "mismatch"
}`,
		"container": `type Node struct{ A []int }
func run()string{
	x:=map[int][]Node{1:{{[]int{2}}}}
	y:=map[int][]Node{1:{{[]int{2}}}}
	if !reflect.DeepEqual(x,y){return "different"}
	y[1][0].A[0]++
	if !reflect.DeepEqual(x,y) && !reflect.DeepEqual([]Node{},[]Node(nil)){return "ok"}
	return "equal"
}`,
		"recursive": `type M map[string]any
func run()string{
	x,y:=M{},M{}
	x["x"]=x
	y["x"]=y
	if reflect.DeepEqual(x,y) {return "ok"}
	return "wrong"
}`,
		"interface": `type S struct{ X any }
func run()string{
	v:=reflect.ValueOf(S{[]int{1}})
	if v.Comparable() || v.IsZero() || v.Field(0).Comparable(){return "wrong"}
	z:=reflect.Zero(v.Type())
	if z.IsZero() && z.Comparable() && z.Equal(reflect.ValueOf(S{})){return "ok"}
	return "zero"
}`,
		"scalar": `func run()string{
	x,y:=reflect.ValueOf(42),reflect.ValueOf(42)
	if x.Equal(y) && x.Comparable() && !x.IsZero() && !reflect.ValueOf(nil).Comparable(){return "ok"}
	return "wrong"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectDeepEqual(t *testing.T) {
	type key struct{ N int }
	type parts struct{ Prefix, Full []int }
	x, y := []int{1, 2}, []int{1, 3}
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"native map", `return reflect.DeepEqual(map[string]any{"a": nil}, map[string]any{"b": nil})`,
			reflect.DeepEqual(map[string]any{"a": nil}, map[string]any{"b": nil})},
		{"script map", `type key struct{ N int }
			return reflect.DeepEqual(map[key]any{{1}: nil}, map[key]any{{2}: nil})`,
			reflect.DeepEqual(map[key]any{{1}: nil}, map[key]any{{2}: nil})},
		{"shared prefix", `type parts struct{ Prefix, Full []int }
			x, y := []int{1, 2}, []int{1, 3}
			return reflect.DeepEqual(parts{x[:1], x}, parts{y[:1], y})`,
			reflect.DeepEqual(parts{x[:1], x}, parts{y[:1], y})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "reflect"
func run() bool {`+tc.body+`}`, nil)
			ixgotest.CheckRoundTrip(t, p, tc.want)
		})
	}
}

// Value.Equal compares the dynamic values, even when one lookup missed.
func TestReflectEqualNilInterface(t *testing.T) {
	m := reflect.ValueOf(map[int]any{0: nil})
	want := m.MapIndex(reflect.ValueOf(0)).Equal(m.MapIndex(reflect.ValueOf(1)))
	p := ixgotest.Compile(t, `import "reflect"
func run() bool {
	m := reflect.ValueOf(map[int]any{0:nil})
	return m.MapIndex(reflect.ValueOf(0)).Equal(m.MapIndex(reflect.ValueOf(1)))
}`, nil)
	ixgotest.CheckRoundTrip(t, p, want)
}

func TestReflectEqualFieldOrder(t *testing.T) {
	type record struct {
		ID    int
		Items []int
	}
	want := reflect.ValueOf(record{ID: 1}).Equal(reflect.ValueOf(record{}))
	p := ixgotest.Compile(t, `import "reflect"
type record struct{ ID int; Items []int }
func run() bool {
	return reflect.ValueOf(record{ID:1}).Equal(reflect.ValueOf(record{}))
}
func fails() (ok bool) {
	defer func(){ok = recover() != nil}()
	v := reflect.ValueOf(record{})
	v.Equal(v)
	return false
}`, nil)
	ixgotest.CheckRoundTrip(t, p, want)
	ixgotest.CheckPredicates(t, p, "fails")
}

func TestReflectDeepEqualCycles(t *testing.T) {
	p := ixgotest.Compile(t, `import ("reflect"; "math")
type views struct{ Prefix, Full []any }
func run() string {
	x, y := make([]any, 2), make([]any, 2)
	x[0], y[0] = x[:1], y[:1]
	a, b := views{x[:1], x}, views{y[:1], y}
	if !reflect.DeepEqual(a,b) {return "equal cycles"}
	y[1] = 2
	if reflect.DeepEqual(a,b) {return "different tails"}
	if reflect.DeepEqual(x[:0], []any(nil)) || !reflect.DeepEqual(x[:0], []any{}) {
		return "empty slice"
	}
	n := math.NaN()
	m := map[float64]any{n:nil}
	if !reflect.DeepEqual(m,m) || reflect.DeepEqual(m,map[float64]any{n:nil}) {
		return "NaN key"
	}
	s := []float64{n}
	if !reflect.DeepEqual(s,s[:]) || reflect.DeepEqual(s,[]float64{n}) {
		return "NaN element"
	}
	if !reflect.DeepEqual(map[string]any{"x":nil}, map[string]any{"x":nil}) {
		return "present nil"
	}
	return "ok"
}`, nil)
	ixgotest.CheckRoundTrip(t, p, "ok")
}
