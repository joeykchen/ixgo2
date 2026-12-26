package image_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageReadOnlyTypeIdentity(t *testing.T) {
	const source = `
import "reflect"
type Item struct { N int }
type Alias=Item
func (v Item) Read() int { return v.N }
func Check()bool{
 a,b:=reflect.TypeOf(Item{}),reflect.TypeOf(Alias{})
 return a==b&&reflect.TypeOf(&Item{})==reflect.PointerTo(b)
}
`
	for _, expose := range []bool{false, true} {
		p, err := (compiler.Options{ExposeMethods: expose}).CompileFiles(map[string]string{"main.go": "package main\n" + source}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			p = ixgotest.RoundTrip(t, p)
			if _, ok := p.Type("Item"); ok != expose {
				t.Fatal("type visibility changed")
			}
			i := ixgotest.New(t, p)
			if !ixgotest.Invoke(t, i, "Check").Bool() {
				t.Fatal("distinct views of same type")
			}
			if expose {
				v, err := i.Named("Alias", x.Record(x.Int(42)))
				if err != nil {
					t.Fatal(err)
				}
				read, err := i.BindMethod(v.Interface(), "Read")
				if err != nil {
					t.Fatal(err)
				}
				if n := ixgotest.Call(t, read.Func()).Int(); n != 42 {
					t.Fatal(n)
				}
			}
		}
	}
}

// The entry has no direct call to Read. Its method wrapper and target
// must both survive pruning and a second numbering of the loaded image.
func TestImageEntryReflectedMethod(t *testing.T) {
	p := ixgotest.CompileMethods(t, `import "reflect"
func unused() int { return -1 }
type Item struct { N int }
func (v Item) Read() int { return v.N }
func Run() int {
    m := reflect.ValueOf(Item{42}).MethodByName("Read")
    return int(m.Call(nil)[0].Int())
}`)
	for range 2 {
		rows, err := x.ExplainEntryPoints(p, "Run")
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int{}
		for _, row := range rows {
			if row.Parent < 0 {
				counts[row.Reason]++
			}
			if row.Reason == "reflect.wrapper" && !row.MethodWrap {
				t.Fatal(row)
			}
		}
		for _, reason := range []string{"receiver.method", "reflect.invoke", "reflect.wrapper"} {
			if counts[reason] == 0 {
				t.Fatalf("missing %s in %v", reason, counts)
			}
		}
		data, err := x.MarshalEntryPoints(p, "Run")
		if err != nil {
			t.Fatal(err)
		}
		p, err = x.LoadBytecode(data)
		if err != nil {
			t.Fatal(err)
		}
		if p.HasFunction("unused") {
			t.Fatal("retained unrelated function")
		}
		if got := ixgotest.Run(t, p, "Run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestImageReflectCallable(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
func Run(){reflect.ValueOf(func(){}).Call(nil)}
`, nil)
	ixgotest.Run(t, ixgotest.RoundTrip(t, p), "Run")
}

func TestImageReflectedFields(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 func local[T any](n T)any{type Row struct{_ int; hidden T};return Row{8,n}}
 func Run()bool{
 a,b:=local(42),local("x")
 t,u:=reflect.TypeOf(a),reflect.TypeOf(b)
 f,ok:=t.FieldByName("hidden")
 v:=reflect.ValueOf(a)
 return ok&&f.PkgPath=="main"&&f.Type==reflect.TypeOf(0)&&t!=u&&t.String()!=u.String()&&
    t.Comparable()&&!reflect.TypeOf(Run).Comparable()&&v.Field(0).Int()==0&&v.Field(1).Int()==42
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		if !ixgotest.Run(t, p, "Run").Bool() {
			t.Fatal("lost type or field metadata")
		}
	}
}

func TestImageReflectAdapters(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 import "reflect"
 type Number int
 type Reader interface{ Read() int; private() }
 func(n Number) Read()int{return int(n)}
 func(n Number) private(){}
 func Run()int{
    t:=reflect.TypeOf((*Reader)(nil)).Elem()
    if t.NumMethod()!=2||t.Method(1).Func.IsValid(){panic("abstract method")}
    v:=reflect.New(reflect.TypeOf(Number(0))).Elem()
    v.SetInt(40)
    meth:=v.MethodByName("Read")
    expr:=v.Type().Method(0).Func
    a:=meth.Call(nil)[0].Int()
    b:=expr.Call([]reflect.Value{v})[0].Int()
    if a!=b{panic("method expression")}
    sig:=reflect.TypeOf((func(func()int,...int)(int,string))(nil))
    f:=reflect.MakeFunc(sig,func(args []reflect.Value)[]reflect.Value{
      n:=args[0].Interface().(func()int)()
      for _,x:=range args[1].Interface().([]int){n+=x}
      return []reflect.Value{reflect.ValueOf(n),reflect.ValueOf("ok")}
    })
    out:=f.CallSlice([]reflect.Value{meth,reflect.ValueOf([]int{1,1})})
    if out[1].String()!="ok"{panic("string")}
    return int(out[0].Int())
 }
 `)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		i := ixgotest.New(t, p)
		v, err := i.Named("Number", x.Int(40))
		if err != nil {
			t.Fatal(err)
		}
		m, err := i.BindMethod(v.Interface(), "Read")
		if err != nil {
			t.Fatal(err)
		}
		if n := ixgotest.Call(t, m.Func()).Int(); n != 40 {
			t.Fatal(n)
		}
		f := ixgotest.Bind(t, i, "Run")
		f.Budget = 1
		result, err := f.Call()
		steps := 0
		for errors.Is(err, x.ErrBudget) && steps < 2000 {
			steps++
			result, err = f.Resume()
		}
		if err != nil || result.Int() != 42 || steps < 10 {
			t.Fatal(result, err, steps)
		}
	}
}
