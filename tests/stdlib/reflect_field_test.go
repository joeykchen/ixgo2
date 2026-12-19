package stdlib_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectStructFields(t *testing.T) {
	type Sub struct{ Label string }
	type Top struct {
		N byte
		*Sub
		hidden int
	}
	offset := reflect.TypeFor[Top]().Field(2).Offset
	p := ixgotest.Compile(t, `import "reflect"
    type Sub struct { Label string "json:\"name\"" }
    type Top struct{N byte; *Sub; hidden int}
    func run()uintptr{
        t:=reflect.TypeOf(Top{})
        if t.NumField()!=3||!t.Field(1).Anonymous{panic("embedded")}
        label,ok:=t.FieldByName("Label")
        if !ok||label.Index[0]!=1||label.Index[1]!=0||label.Type!=reflect.TypeOf("")||!label.IsExported(){panic("promoted")}
        if tag,ok:=label.Tag.Lookup("json"); !ok||tag!="name"||label.Tag.Get("json")!=tag{panic("tag")}
        if t.FieldByIndex(label.Index).Name!="Label"{panic("index")}
        label.Index[0]=7
        again,_:=t.FieldByName("Label")
        if again.Index[0]!=1{panic("shared index")}
        field:=t.FieldByName
        f,ok:=field("hidden")
        if !ok||f.IsExported()||f.PkgPath!="main"{panic("private")}
        return f.Offset
    }`, nil)
	if got := ixgotest.Run(t, p, "run").Uintptr(); got != offset {
		t.Fatalf("offset %d want %d", got, offset)
	}
}

func TestReflectFieldByIndex(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Row struct{ X int }
	type Ptr *Row
	type Table struct{ P Ptr }
	func invalid() (caught bool) {
		defer func(){ caught = recover() != nil }()
		reflect.TypeOf(0).FieldByIndex(nil)
		return
	}
	func run() bool {
		t := reflect.TypeOf(Table{})
		root := t.FieldByIndex(nil)
		row := Row{42}
		v := reflect.ValueOf(Table{&row})
		path := []int{0, 0}
		f := t.FieldByIndex(path)
		return root.Type == t && root.Index == nil && f.Name == "X" &&
			len(f.Index) == 1 && f.Index[0] == 0 &&
			v.FieldByIndex(path).Int() == 42 && invalid()
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectFieldAmbiguity(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Node struct { *Node; Label int }
    type Left struct { Node }
    type Right struct { *Node }
    type Pair struct{Left; Right}
    func run()bool{
        a:=reflect.TypeOf(Pair{})
        z,ok:=a.FieldByName("Label")
        if ok||z.Name!=""||z.Type!=nil||z.Index!=nil{return false}
        _,ok=reflect.TypeOf(Node{}).FieldByName("missing")
        if ok{return false}
        t:=reflect.TypeOf(struct{Pair; Label bool}{})
        f,ok:=t.FieldByName("Label")
        return ok&&len(f.Index)==1&&f.Index[0]==1&&f.Type==reflect.TypeOf(true)
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("incorrect field promotion")
	}
}

func TestReflectEmbeddedFieldAccess(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type row struct{ Number int }
	type pointer struct{ *row }
	type table struct{ row; plain pointer }
	func run() bool {
		x := table{row{1}, pointer{&row{2}}}
		v := reflect.ValueOf(&x).Elem()
		embedded := v.Field(0)
		if embedded.CanSet() || embedded.CanInterface() { return false }
		n := v.FieldByName("Number")
		if !n.CanSet() || !n.CanInterface() { return false }
		n.SetInt(4)
		if embedded.Addr().Elem().Field(0).Interface().(int) != 4 { return false }
		private := v.Field(1).FieldByName("Number")
		if private.CanSet() || private.CanInterface() { return false }
		p := reflect.ValueOf(&x.plain).Elem().FieldByIndex([]int{0,0})
		p.SetInt(7)
		return x.Number == 4 && x.plain.Number == 7
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectEmbeddedElementAccess(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Row struct{ Number int }
	type rows []Row
	type face interface{}
	type table struct{ rows; face }
	func run() bool {
		x := table{rows{{1}}, &Row{2}}
		v := reflect.ValueOf(&x).Elem()
		a := v.Field(0).Index(0).Field(0)
		b := v.Field(1).Elem().Elem().Field(0)
		return !a.CanSet() && !a.CanInterface() && !b.CanSet() && !b.CanInterface()
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
