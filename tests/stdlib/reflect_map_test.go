package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectScriptMap(t *testing.T) {
	for name, src := range map[string]string{
		"copyIter": `type S struct{ N int }
func run()string{
	m:=map[S]S{{1}:{41}}
	it:=reflect.ValueOf(m).MapRange()
	var k,v S
	if !it.Next(){return "empty"}
	reflect.ValueOf(&k).Elem().SetIterKey(it)
	reflect.ValueOf(&v).Elem().SetIterValue(it)
	v.N++
	if k.N==1 && v.N==42 && m[k].N==41 {return "ok"}
	return "aliased"
}`,
		"invalidIter": `func fails(f func())(ok bool){defer func(){ok=recover()!=nil}();f();return}
func run()string{
	it:=reflect.ValueOf(map[int]int{1:2}).MapRange()
	var n int
	v:=reflect.ValueOf(&n).Elem()
	if !fails(func(){v.SetIterKey(it)}) || !it.Next(){return "before Next"}
	if !fails(func(){reflect.ValueOf(n).SetIterKey(it)}){return "unsettable"}
	if !fails(func(){reflect.ValueOf(new(string)).Elem().SetIterValue(it)}){return "type mismatch"}
	if it.Next() || !fails(func(){v.SetIterValue(it)}){return "after Next"}
	return "ok"
}`,
		"record": `type S struct{ N int }
func run()string{
	m:=map[string]S{}
	v,k:=reflect.ValueOf(m),reflect.ValueOf("a")
	x:=S{42}
	v.SetMapIndex(k,reflect.ValueOf(&x).Elem())
	x.N++
	got:=v.MapIndex(k)
	if got.CanSet() || got.Field(0).Int()!=42 || m["a"].N!=42 {return "bad snapshot"}
	v.SetMapIndex(k,reflect.Value{})
	if len(m)!=0 || v.MapIndex(k).IsValid(){return "not deleted"}
	return "ok"
}`,
		"nested": `type S struct{ N int }
func run()string{
	m:=map[S][]S{}
	v,k:=reflect.ValueOf(m),reflect.ValueOf(S{1})
	v.SetMapIndex(k,reflect.ValueOf([]S{{42}}))
	it:=v.MapRange()
	if it.Next() && it.Key().Interface().(S).N==1 && it.Value().Index(0).Field(0).Int()==42 && !it.Next() &&
		v.MapKeys()[0].Type()==v.Type().Key() && v.MapIndex(k).Interface().([]S)[0].N==42{return "ok"}
	return "wrong"
}`,
		"native": `func run()string{
	m:=map[string]int{"x":42}
	v:=reflect.ValueOf(m)
	it:=v.MapRange()
	if !it.Next() || it.Value().Int()!=42 || it.Key().String()!="x" || it.Next(){return "cursor"}
	it.Reset(v)
	if it.Next() && v.MapKeys()[0].String()=="x" {return "ok"}
	return "reset"
}`,
		"recursive": `type M map[int]M
func run()string{
	v:=reflect.MakeMap(reflect.TypeOf(M{}))
	k:=reflect.ValueOf(7)
	v.SetMapIndex(k,v)
	if v.MapIndex(k).MapIndex(k).Len()==1{return "ok"}
	return "wrong"
}`,
		"interface": `type S struct{ N int }
func run()string{
	m:=map[any]any{}
	k,v:=reflect.ValueOf(S{1}),reflect.ValueOf(m)
	v.SetMapIndex(k,reflect.ValueOf(S{42}))
	if v.MapIndex(k).Elem().Interface().(S).N==42 && v.MapKeys()[0].Elem().Field(0).Int()==1{return "ok"}
	return "wrong"
}`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}
