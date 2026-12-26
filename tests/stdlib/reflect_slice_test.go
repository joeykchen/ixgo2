package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectScriptSlice(t *testing.T) {
	for name, src := range map[string]string{
		"record": `type S struct{ X int }
func run() string {
	v:=reflect.MakeSlice(reflect.TypeOf([]S{}),1,2)
	v.Index(0).Field(0).SetInt(42)
	w:=reflect.Append(v,v.Index(0))
	w.Index(0).Field(0).SetInt(9)
	if v.Interface().([]S)[0].X==9 && w.Interface().([]S)[1].X==42{return "ok"}
	return "wrong"
}`,
		"copy": `type S struct{ X int }
func run()string{
	a:=[]S{{40},{2},{0}}
	p:=&a[1].X
	n:=reflect.Copy(reflect.ValueOf(a[1:]),reflect.ValueOf(a))
	var b [2]S
	reflect.Copy(reflect.ValueOf(&b).Elem(),reflect.ValueOf(a[1:]))
	a[1].X++
	if n==2 && *p==41 && b[0].X+b[1].X==42{return "ok"}
	return "wrong"
}`,
		"overlap": `type S struct{ X int }
func run()string{
	a:=[]S{{1},{2},{3},{4}}
	p:=&a[2].X
	dst,src:=a[:1],a[:3]
	w:=reflect.AppendSlice(reflect.ValueOf(&dst).Elem(),reflect.ValueOf(&src).Elem()).Interface().([]S)
	if len(w)!=4 || w[1].X!=1 || *p!=2 || w[3].X!=3{return "overlap"}
	w[2].X=42
	if *p!=42 || w[1].X!=1{return "alias"}
	return "ok"
}`,
		"self": `type S struct{ X int }
func run()string{
	a:=[]S{{42}}
	v:=reflect.ValueOf(a)
	w:=reflect.AppendSlice(v,v).Interface().([]S)
	w[1].X++
	w[0].X++
	if a[0].X==42 && w[1].X==43{return "ok"}
	return "wrong"
}`,
		"nested": `type S struct{ X int }
func run()string{
	v:=reflect.MakeSlice(reflect.TypeOf([][]S{}),1,2)
	w:=reflect.Append(v,reflect.ValueOf([]S{{42}})).Interface().([][]S)
	if w[0]==nil && w[1][0].X==42{return "ok"}
	return "wrong"
}`,
		"references": `type S struct{ X int }
func run()string{
	s:=S{1}
	a:=[]*int{&s.X}
	v:=reflect.ValueOf(a)
	b:=reflect.AppendSlice(reflect.Append(v,v.Index(0)),v).Interface().([]*int)
	*b[2]=42
	if len(b)==3 && *b[0]==42 && *b[1]==42 && s.X==42{return "ok"}
	return "wrong"
}`,
		"array": `func run()string{
	v:=reflect.MakeSlice(reflect.TypeOf([][2]int{}),1,3)
	w:=reflect.Append(v,reflect.ValueOf([2]int{40,2})).Interface().([][2]int)
	if w[0][1]==0 && w[1][0]+w[1][1]==42{return "ok"}
	return "wrong"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectSwapper(t *testing.T) {
	ixgotest.CheckBoundString(t, `import "reflect"
type S struct{ X int }
func run()string{
	a:=[]S{{1},{42}}
	p:=&a[0].X
	swap:=reflect.Swapper(a)
	swap(0,1)
	b:=[]int{0,42}
	reflect.Swapper(b)(0,1)
	if b[0]==42 && *p==42 && a[1].X==1{return "ok"}
	return "wrong"
}`, nil, "ok")
}

func TestReflectNamedSequence(t *testing.T) {
	for name, src := range map[string]string{
		"nil slice": `type ID int
type IDs []ID
func run()string{
	var ids IDs
	v:=reflect.ValueOf(&ids).Elem()
	s:=v.Slice(0,0)
	if !s.IsNil() || s.Type()!=v.Type() || s.CanAddr(){return "slice"}
	w:=reflect.Append(s,reflect.ValueOf(ID(42)))
	if !v.IsNil() || w.Type()!=v.Type() || w.Interface().(IDs)[0]!=42{return "append"}
	return "ok"
}`,
		"scalar": `type ID int
func run()string{
	a:=[]ID{40}
	v:=reflect.ValueOf(a)
	v.Index(0).SetInt(41)
	if a[0]!=41 || v.Index(0).Interface().(ID)!=41{return "index"}
	b:=reflect.Append(v,reflect.ValueOf(ID(42))).Interface().([]ID)
	if b[1]==42{return "ok"}
	return "append"
}`,
		"interface": `type I interface{N() int}
type T int
func(t T)N()int{return int(t)}
func run()string{
	v:=reflect.MakeSlice(reflect.TypeOf([]I{}),1,2)
	v.Index(0).Set(reflect.ValueOf(T(42)))
	b:=reflect.Append(v,v.Index(0))
	if b.Interface().([]I)[1].N()==42 && b.Index(1).Elem().Int()==42{return "ok"}
	return "bad"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectSubslice(t *testing.T) {
	for name, src := range map[string]string{
		"array": `type R struct{N int}
func run()string{
	a:=[3]R{{1},{2},{3}}
	v:=reflect.ValueOf(&a).Elem().Slice(1,2)
	p:=v.Index(0).Field(0)
	a=[3]R{{4},{5},{6}}
	if p.Int()!=5 || v.Len()!=1 || v.Cap()!=2 || v.CanAddr(){return "detached"}
	p.SetInt(42)
	if a[1].N==42{return "ok"}
	return "write"
}`,
		"named": `type ID int;type S []ID
func run()string{
	s:=S{1,2,3,4}
	v:=reflect.ValueOf(s[:1])
	w:=v.Slice3(1,2,3)
	w.Index(0).SetInt(42)
	if w.Len()==1 && w.Cap()==2 && s[1]==42 && w.Type()==v.Type(){return "ok"}
	return "bad"
}`,
		"limits": `type R struct{X int}
func rejected(v reflect.Value,three bool)(ok bool){
	defer func(){ ok=recover()!=nil }()
	if three {v.Slice3(0,1,2)} else {v.Slice(0,1)}
	return false
}
func run()string{
	if !rejected(reflect.ValueOf([1]R{}),false){return "array"}
	if !rejected(reflect.ValueOf([]int{1}),true){return "capacity"}
	if !rejected(reflect.ValueOf("42"),true){return "string"}
	return "ok"
}`,
		"string and access": `type S string;type R struct{a []int}
func run()string{
	v:=reflect.ValueOf(R{[]int{42}}).Field(0).Slice(0,1)
	if v.CanInterface() || v.Index(0).CanSet() || v.Index(0).Int()!=42{return "access"}
	if reflect.ValueOf(S("a42b")).Slice(1,3).Interface().(S)=="42"{return "ok"}
	return "string"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}
