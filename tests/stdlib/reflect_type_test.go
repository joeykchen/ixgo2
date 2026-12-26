package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectMethodExpressions(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Number int
    func (n Number) Add(x int)int{return int(n)+x}
    func (n Number) private() {}
    type Outer struct{Number}
    type Has interface{Add(int)int; private()}
    func run()bool{
        o:=Outer{Number(4)}
        typ:=reflect.TypeOf(o)
        if typ.NumMethod()!=1{return false}
        m,ok:=typ.MethodByName("Add")
        if !ok||m.Index!=0||m.PkgPath!=""||!m.IsExported()||m.Type!=reflect.TypeOf(Outer.Add){return false}
        if m.Func.Interface().(func(Outer,int)int)(o,2)!=6{return false}
        if typ.Method(0).Func.Call([]reflect.Value{reflect.ValueOf(o),reflect.ValueOf(3)})[0].Int()!=7{return false}
        none,ok:=typ.MethodByName("private")
        if ok||none.Func.IsValid()||none.Type!=nil{return false}
        h:=reflect.TypeOf((*Has)(nil)).Elem()
        priv,ok:=h.MethodByName("private")
        return ok&&h.NumMethod()==2&&priv.PkgPath=="main"&&!priv.IsExported()&&!priv.Func.IsValid()
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("incorrect method expression")
	}
}

func TestReflectExpressionRecover(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Huge [8192]byte
    var value int
    func(Huge)M(){ value=recover().(int) }
    func fail(){
        f:=reflect.TypeOf(Huge{}).Method(0).Func.Interface().(func(Huge))
        defer f(Huge{})
        panic(31)
    }
    func run()int{fail();return value}
    `, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 31 {
		t.Fatal(got)
	}
}

func TestReflectCompositeTypes(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Key struct{ ID int }
	type Row struct{ Key Key }
	type Table map[Key]bool
	type Pair [2]Key
	func run() bool {
		k := reflect.TypeOf(Key{})
		b := reflect.TypeOf(true)
		var table Table
		mt := reflect.MapOf(k, b)
		m := reflect.MakeMap(mt)
		m.SetMapIndex(reflect.ValueOf(Key{4}), reflect.ValueOf(true))
		reflect.ValueOf(&table).Elem().Set(m)
		if !table[Key{4}] || mt.Name() != "" || mt.Key() != k || mt.Elem() != b { return false }
		var pair Pair
		a := reflect.New(reflect.ArrayOf(2, k)).Elem()
		a.Index(1).Set(reflect.ValueOf(Key{7}))
		reflect.ValueOf(&pair).Elem().Set(a)
		if pair[1].ID != 7 || a.Type().Name() != "" { return false }
		fields := []reflect.StructField{{Name:"Key", Type:k}}
		s := reflect.New(reflect.StructOf(fields)).Elem()
		s.Field(0).Set(reflect.ValueOf(Key{9}))
		var row Row
		reflect.ValueOf(&row).Elem().Set(s)
		if row.Key.ID != 9 || s.Type().Name() != "" { return false }
		fields[0] = reflect.StructField{Name:"Values",Type:reflect.ArrayOf(3,reflect.TypeOf(0)), Tag:"test"}
		st := reflect.StructOf(fields)
		v := reflect.New(st).Elem()
		v.Field(0).Index(1).SetInt(42)
		if v.Field(0).Index(1).Int()!=42 || st!=reflect.StructOf(fields) || st.Field(0).Tag!="test" { return false }
		dynamic := reflect.MakeMap(reflect.MapOf(b,st))
		key := reflect.ValueOf(true)
		dynamic.SetMapIndex(key, v)
		if dynamic.MapIndex(key).Field(0).Index(1).Int() != 42 {return false}
		dynamic.SetMapIndex(key, reflect.Value{})
		return dynamic.Len() == 0
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectCompositeLimits(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func fails(f func()) (ok bool) {
		defer func(){ok=recover()!=nil}()
		f()
		return
	}
	func run() bool {
		n := reflect.TypeOf(0)
		a := reflect.ArrayOf(1024, reflect.TypeOf(byte(0)))
		return fails(func(){reflect.ArrayOf(-1,n)}) &&
			fails(func(){reflect.ArrayOf(1<<24, a)}) &&
			fails(func(){reflect.ArrayOf(1<<16, a)}) &&
			fails(func(){reflect.MakeSlice(reflect.SliceOf(a),0,1<<16)}) &&
			fails(func(){reflect.MakeMapWithSize(reflect.MapOf(n,a),1<<16)}) &&
			fails(func(){reflect.MapOf(reflect.SliceOf(n), n)}) &&
			fails(func(){reflect.StructOf([]reflect.StructField{{Name:"N"}})}) &&
			fails(func(){reflect.StructOf([]reflect.StructField{{Name:"N",Type:n}, {Name:"N",Type:n}})})
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectDynamicMapKeys(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Key struct{ N int }
	type List []int
	func run() (ok bool) {
		anyType := reflect.TypeOf((*any)(nil)).Elem()
		st := reflect.StructOf([]reflect.StructField{{Name:"X", Type:reflect.ArrayOf(1,anyType)}})
		a, b := reflect.New(st).Elem(), reflect.New(st).Elem()
		a.Field(0).Index(0).Set(reflect.ValueOf(Key{3}))
		b.Field(0).Index(0).Set(reflect.ValueOf(Key{3}))
		m := reflect.MakeMap(reflect.MapOf(st, reflect.TypeOf(true)))
		m.SetMapIndex(a, reflect.ValueOf(true))
		if !a.Equal(b) || !m.MapIndex(b).Bool() {return false}
		b.Field(0).Index(0).Set(reflect.ValueOf(List{}))
		if b.Comparable() {return false}
		m = reflect.MakeMap(reflect.MapOf(anyType, reflect.TypeOf(true)))
		m.SetMapIndex(reflect.ValueOf(Key{3}), reflect.ValueOf(true))
		if !m.MapIndex(reflect.ValueOf(Key{3})).Bool() {return false}
		m.SetMapIndex(reflect.ValueOf(Key{3}), reflect.Value{})
		if m.Len()!=0 {return false}
		defer func(){ok=recover()!=nil}()
		m.SetMapIndex(reflect.ValueOf(List{}), reflect.ValueOf(false))
		return false
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectCompositeQuota(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func run() (ok bool) {
		n := reflect.TypeOf(0)
		for j:=0; j<1024; j++ {reflect.ArrayOf(j,n)}
		if reflect.ArrayOf(1,n) != reflect.TypeOf([1]int{}) {return false}
		defer func(){ok=recover()!=nil}()
		reflect.ArrayOf(1024,n)
		return false
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
