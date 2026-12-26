package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectValues(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Number int
    type Row struct{_ int; Label string; value Number; Any any}
    var calls int
    var global reflect.Value
    func compute()int{calls++; return 5}
    func run()bool{
        x:=Row{compute(),"ab",8,nil}
        v:=reflect.ValueOf(x)
        x.Label="other"
        if calls!=1||v.NumField()!=4||v.Field(0).Int()!=0||v.Field(1).String()!="ab"{return false}
        f:=v.Field(2)
        if f.Int()!=8||f.CanInterface()||f.Type()!=reflect.TypeOf(Number(0)){return false}
        if !v.Field(3).IsNil(){return false}
        if v.Interface().(Row).Label!="ab"{return false}
        a:=[]reflect.Value{reflect.ValueOf(3),reflect.ValueOf("xy"),reflect.ValueOf(nil)}
        var zero reflect.Value
        if global!=zero || (reflect.Value{})!=zero || zero.IsValid()||a[2]!=zero||a[0].Int()!=3||a[1].Index(0).Uint()!=120{return false}
        return reflect.ValueOf(2.5).Float()==2.5 && reflect.ValueOf(true).Bool()
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("reflect.Value read failed")
	}
}

func TestReflectValueArray(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	var values [2]reflect.Value
	func run() bool {
		n := 40
		values[0] = reflect.ValueOf(&n).Elem()
		saved := values
		v := reflect.ValueOf(saved)
		if saved != values || !v.Comparable() || !v.Equal(reflect.ValueOf(values)) { return false }
		view := values[:]
		view[0].SetInt(42)
		view[0] = reflect.Value{}
		return n == 42 && saved[0].Int() == 42 && !values[0].IsValid() &&
			saved != values && !v.IsZero() && reflect.ValueOf(values).IsZero() && !reflect.DeepEqual(saved, values)
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectPrivateField(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    func run()(panicked bool){
        defer func(){panicked=recover()!=nil}()
        reflect.ValueOf(struct{x int}{1}).Field(0).Interface()
        return false
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("unexported field escaped")
	}
}

func TestReflectBytes(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Data []byte
	type Octet byte
	type Array [2]byte
	func run()bool{
		s:=Data("abc")
		b:=reflect.ValueOf(s).Bytes()
		b[0]='A'
		if string(s)!="Abc"||cap(s)!=cap(b){return false}
		d:=[]Octet{1,2,3}
		reflect.ValueOf(d).Bytes()[1]=4
		if d[1]!=4{return false}
		var nilSlice Data
		if reflect.ValueOf(nilSlice).Bytes()!=nil||reflect.ValueOf(Data{}).Bytes()==nil{return false}
		a:=Array{1,2}
		saved:=a
		view:=reflect.ValueOf(&a).Elem().Bytes()
		view[0]=4
		if a[0]!=4||saved[0]!=1{return false}
		a=Array{5,6}
		return view[0]==5&&view[1]==6
	}`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("Bytes view lost slice or array identity")
	}
}

func TestReflectBytesInvalid(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func bad(x any)(ok bool){defer func(){ok=recover()!=nil}(); reflect.ValueOf(x).Bytes();return}
	func run()bool{return bad([1]byte{1})&&bad([]int{1})&&bad("str")&&bad(nil)}`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("Bytes accepted invalid input")
	}
}
