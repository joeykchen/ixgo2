package stdlib_test

import (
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
