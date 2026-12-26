package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectConversion(t *testing.T) {
	for name, src := range map[string]string{
		"scalar": `type ID int
func run()string{
	a:=reflect.ValueOf(42)
	b:=reflect.TypeOf(ID(0))
	v:=a.Convert(b)
	if a.CanConvert(b) && a.Type().ConvertibleTo(b) && !a.Type().AssignableTo(b) && !v.CanSet() &&
	v.Interface().(ID)==42 && v.Convert(reflect.TypeOf(int64(0))).Int()==42 && !a.CanConvert(reflect.TypeOf(false)){return "ok"}
	return "bad"
}`,
		"interface": `type T int
func (T) N()int{return 42}
type I interface{ N()int }
func run()string{
	v:=reflect.ValueOf(T(1))
	t:=reflect.TypeFor[I]()
	if v.Type().Implements(t) && v.Type().AssignableTo(t) && !reflect.TypeOf(1).Implements(t) &&
	v.Convert(t).Interface().(I).N()==42{return "ok"}
	return "bad"
}`,
		"record": `type A struct{ N int };type B struct{N int}
func run()string{
	a:=A{42}
	x:=reflect.ValueOf(&a).Elem()
	b:=x.Convert(reflect.TypeOf(B{}))
	a.N++
	if !b.CanSet() && b.Interface().(B).N==42{return "ok"}
	return "bad"
}`,
		"fields": `type A struct{X,Y int};type B struct{X int};type S struct{A; *B; *S; Z int}
func run()string{
	a:=reflect.VisibleFields(reflect.TypeOf(S{}))
	if len(a)==5 && a[0].Name=="A" && a[1].Name=="Y" && a[1].Index[1]==1 && a[4].Name=="Z" {return "ok"}
	return "bad"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectCompositeConversions(t *testing.T) {
	for name, src := range map[string]string{
		"slice length and alias": `type R struct{ N int };type A [2]R
func run() string {
	s:=[]R{{41},{9}}
	v:=reflect.ValueOf(s)
	a,p:=reflect.TypeOf(A{}),reflect.TypeOf((*A)(nil))
	short:=reflect.ValueOf(s[:1])
	if a.Len()!=2 || !short.Type().ConvertibleTo(a) || short.CanConvert(a) || short.CanConvert(p) {return "short"}
	b:=v.Convert(a)
	x:=v.Convert(p)
	x.Elem().Index(0).Field(0).SetInt(42)
	if b.CanAddr() || b.Interface().(A)[0].N!=41 || s[0].N!=42 || x.Interface().(*A)!=(*A)(s){return "alias"}
	return "ok"
}`,
		"zero length": `func run()string{
	d:=reflect.TypeOf((*[0]int)(nil))
	if !reflect.ValueOf([]int(nil)).Convert(d).IsNil() || reflect.ValueOf([]int{}).Convert(d).IsNil(){return "nil"}
	return "ok"
}`,
		"tagged key": `type A map[struct{N int "a"}]int
type B map[struct{N int "b"}]int
func run()string{
	x,y:=struct{N int "a"}{1},struct{N int "b"}{1}
	a:=A{x:40}
	b:=reflect.ValueOf(a).Convert(reflect.TypeOf(B{}))
	it:=b.MapRange()
	if !it.Next() || it.Key().Type()!=b.Type().Key() || b.MapIndex(it.Key()).Int()!=40{return "key"}
	b.Interface().(B)[y]+=2
	if len(a)!=1 || a[x]!=42 || len(map[any]int{x:1,y:1})!=2{return "identity"}
	return "ok"
}`,
		"tagged pointer": `type A struct{N int "a"};type B struct{N int "b"};type P *A
func run()string{
	a:=A{41};p:=reflect.ValueOf(&a);d:=reflect.TypeOf((*B)(nil))
	if p.Type().AssignableTo(d) || reflect.ValueOf(P(&a)).CanConvert(d){return "identity"}
	p.Convert(d).Elem().Field(0).SetInt(42)
	if a.N!=42 || !reflect.ValueOf((*int)(nil)).Convert(reflect.TypeOf((*int)(nil))).IsNil(){return "write"}
	return "ok"
}`,
		"named slice": `type ID int;type S []ID
func run()string{
	v:=reflect.ValueOf(S{41})
	t:=reflect.SliceOf(reflect.TypeOf(ID(0)))
	if v.CanConvert(reflect.TypeOf([]int{})) || !v.Type().AssignableTo(t){return "identity"}
	v.Convert(t).Index(0).SetInt(42)
	if v.Index(0).Int()!=42{return "alias"}
	return "ok"
}`,
		"function": `type A func(struct{N int "a"})int;type B func(struct{N int "b"})int
func run()string{
	v:=reflect.ValueOf(A(func(x struct{N int "a"})int{return x.N}))
	b:=reflect.TypeOf(B(nil))
	if v.Type().AssignableTo(b) || !v.CanConvert(b) || v.Convert(b).Interface().(B)(struct{N int "b"}{42})!=42{return "tag"}
	return "ok"
}`,
		"method signature": `type I interface{ F(int)int };type J interface{ F(int)string }
func run()string{
	x:=reflect.TypeOf((*I)(nil)).Elem().Method(0).Type
	y:=reflect.TypeOf((*J)(nil)).Elem().Method(0).Type
	if x.NumIn()!=1 || y.NumOut()!=1 || x.In(0)!=y.In(0) || x.Out(0)==y.Out(0) || x.ConvertibleTo(y){return "result"}
	a,b:=reflect.TypeOf((func(...int))(nil)),reflect.TypeOf((func([]int))(nil))
	if !a.IsVariadic() || b.IsVariadic() || a.ConvertibleTo(b) || b.ConvertibleTo(a){return "variadic"}
	return "ok"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectStructOfConversion(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Record struct { N int; Data []int; Value any; P *int; Child struct{ N int } }
	func run() bool {
		t := reflect.TypeOf(Record{})
		fields := reflect.VisibleFields(t)
		fields[0].Tag = "dynamic"
		fields[4].Type = reflect.StructOf([]reflect.StructField{{Name:"N", Type:fields[0].Type, Tag:"nested"}})
		u := reflect.StructOf(fields)
		r := Record{N:1, Data:[]int{2}}
		r.Child.N = 4
		src := reflect.ValueOf(&r).Elem()
		if t.AssignableTo(u) || !src.CanConvert(u) || !u.ConvertibleTo(t) { return false }
		v := src.Convert(u)
		r.N++
		r.Child.N++
		v.Field(1).Index(0).SetInt(3)
		x := v.Convert(t)
		if v.CanAddr() || x.CanAddr() || v.Type() != u || !v.Field(2).IsNil() { return false }
		got := x.Interface().(Record)
		return got.N == 1 && got.Child.N == 4 && got.Data[0] == 3 && r.Data[0] == 3 && got.Value == nil && got.P == nil
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
