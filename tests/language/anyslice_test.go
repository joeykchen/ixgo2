package language_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestAnySlice(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Alias = interface{}
	func pair()([]any,int64){return []any{"a"},11}
	func run()([]any,[]any,any,bool){
		var n []any
		s:=[]Alias{1,"x",3:true,nil,n}
		s[0],s[1]=s[1],s[0]
		s=append(s,uint8(2),[]int(nil))
		s=append(s,3.5)
		s=append(s,append(pair())...)
		buf:=make([]any,len(s)+1)
		copy(buf[1:],s)
		clear(s[1:4])
		var boxed any=n
		out,ok:=boxed.([]any)
		if !ok || out!=nil || boxed==nil {panic("lost typed nil")}
		var last any
		for _,v:=range buf {last=v}
		return buf[1:4:5],s,last,last.(int64)==11
	}
	`, nil)
	for _, budget := range []int{x.DefaultBudget, 1} {
		f := ixgotest.Func(t, p, "run")
		f.Budget = budget
		v, err := f.Call()
		for i := 0; err == x.ErrBudget && i < 500; i++ {
			v, err = f.Resume()
		}
		want := []any{[]any{"x", 1, nil}, []any{"x", nil, nil, nil, nil, []any(nil), uint8(2), []int(nil), 3.5, "a", int64(11)}, int64(11), true}
		if err != nil || !reflect.DeepEqual(v.Interface(), want) || cap(v.Results()[0].Anys()) != 4 {
			t.Fatalf("budget=%d: got %#v, %v", budget, v.Interface(), err)
		}
	}
}

func TestVariadicAny(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	var count int
	func tuple()(int,string,bool){count++;return 7,"a",true}
	func format(first any,v ...any)string{return fmt.Sprintf("%v/%v",first,fmt.Sprint(v...))}
	func collect(v ...any)[]any{return v}
	func run()(string,int,bool){
		n:=collect(nil...)
		return format(tuple()),count,collect()==nil && n==nil && collect([]any{}...)!=nil && fmt.Sprint(nil...)==""
	}
	func edit(v ...any){v[0]="changed"}
	`, nil)
	i := ixgotest.New(t, p)
	got := ixgotest.Invoke(t, i, "run").Interface()
	if !reflect.DeepEqual(got, []any{"7/atrue", 1, true}) {
		t.Fatalf("%#v", got)
	}
	collect := ixgotest.Bind(t, i, "collect")
	values := ixgotest.Call(t, collect, x.Int(1), x.Any(nil), x.Strings(nil), x.Any([]any{3})).Anys()
	if !reflect.DeepEqual(values, []any{1, nil, []string(nil), []any{3}}) {
		t.Fatal(values)
	}
	ixgotest.Invoke(t, i, "edit", x.Anys(values))
	if values[0] != "changed" || ixgotest.Call(t, collect).Anys() != nil || ixgotest.Call(t, collect, x.Anys([]any{})).Anys() == nil {
		t.Fatal("spread lost backing or nil state")
	}
}

func TestHostSpreadAny(t *testing.T) {
	var events [][]any
	p := ixgotest.Compile(t, `
	func run() (any,string,string) {
		values:=make([]any,1,4)
		values[0]=3
		defer sink(values...)
		s:=render("n=",values...)
		return values[0],s,render("",nil...)+render("",[]any{}...)
	}
	func tooMany(){sink([]any{1,2}...)}
	`, x.Bindings{
		"render": func(prefix string, args ...any) string {
			if args == nil {
				return "nil"
			}
			if len(args) == 0 {
				return "empty"
			}
			out := fmt.Sprint(prefix, args[0], "/", cap(args))
			args[0] = true
			return out
		},
		"sink": x.Procedure{Signature: reflect.TypeFor[func(...any)](), Invoke: func(v ...any) { events = append(events, v) }, MaxArgs: 1},
	})
	i := ixgotest.New(t, p)
	got := ixgotest.Invoke(t, i, "run").Interface()
	if !reflect.DeepEqual(got, []any{true, "n=3/4", "nilempty"}) || !reflect.DeepEqual(events, [][]any{{true}}) {
		t.Fatalf("%#v %v", got, events)
	}
	if _, err := ixgotest.Bind(t, i, "tooMany").Call(); err == nil || !strings.Contains(err.Error(), "at most 1") || len(events) != 1 {
		t.Fatalf("%v %v", err, events)
	}
}

func TestAnySliceNamedIdentity(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type N int
	func take(v ...any) bool {return v[0]==N(1) && v[0]!=1 && v[1].(N)==2}
	func run()bool{
		v:=[]any{N(1)};v=append(v,N(2))
		s:=any([]N{1})
		if _,ok:=s.([]int);ok{return false}
		a,ok:=s.([]N)
		return ok && a[0]==N(1) && take(v...) && take(N(1),N(2))
	}
	`, nil))
	if !ixgotest.Invoke(t, inst, "run").Bool() {
		t.Fatal("lost dynamic identity")
	}
}

func TestVariadicMapIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `
 var data = map[string]int{"x": 40}
 var anyData = map[string]any{"x": 40}
 func Source() map[string]int { return data }
 func AnySource() map[string]any { return anyData }
 func Empty() map[string]int { return nil }
 func General() map[any]int { return nil }
 func Update(v ...any) bool {
  m:=v[0].(map[string]int)
  m["x"]++
  v[1].(map[string]int)["x"]++
  return data["x"]==42 && v[2]!=nil && v[2].(map[string]int)==nil
 }
 func UpdateAny(v ...any) bool {
  m := v[0].(map[string]any)
  m["y"] = "ok"
  return anyData["x"] == 40 && anyData["y"] == "ok"
 }
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		source := ixgotest.Invoke(t, i, "Source")
		snap := source.Interface().(map[string]int)
		anySource := ixgotest.Invoke(t, i, "AnySource")
		anySnap := anySource.Interface().(map[string]any)
		empty := ixgotest.Invoke(t, i, "Empty")
		update := ixgotest.Bind(t, i, "Update")
		for _, v := range []x.Value{ixgotest.Invoke(t, i, "General"), x.Record(x.Int(1))} {
			if _, err := update.Call(v); err == nil || !strings.Contains(err.Error(), "cannot box") {
				t.Fatalf("%s: %v", v.Type(), err)
			}
		}
		if !ixgotest.Call(t, update, source, source, empty).Bool() || snap["x"] != 40 || source.Interface().(map[string]int)["x"] != 42 {
			t.Fatal("variadic map alias, nil or snapshot mismatch")
		}
		if !ixgotest.Call(t, ixgotest.Bind(t, i, "UpdateAny"), anySource).Bool() || anySnap["y"] != nil || anySource.Interface().(map[string]any)["y"] != "ok" {
			t.Fatal("variadic map[string]any alias or snapshot mismatch")
		}
	}
}
