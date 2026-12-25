package language_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInterfaceMap(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"nil", `func run()bool{
			m:=map[interface{}]any{nil:nil, 0:false, "":0}
			x,ok:=m[nil]
			if !ok || x!=nil || len(m)!=3 {return false}
			delete(m,nil)
			_,ok=m[nil]
			return !ok && m[0]==false && m[""]==0
		}`},
		{"keys", `type N int;func run()bool {
			i:=1;var ptr *int
			m:=map[any]int{N(1):1,1:2,1.0:3,nil:4,ptr:5,&i:6}
			m[N(i)]++
			var total int
			for k,v:=range m {total+=v;delete(m,k)}
			return total==22 && len(m)==0
		}`},
		{"values", `func run()bool{
			m:=map[string]any{"a":3,"b":"text"};m["a"],m["b"]=m["b"],m["a"]
			m["c"]=nil; var v any=[]int{1}; m["d"]=v; m["d"].([]int)[0]=9
			return m["a"]=="text" && m["b"]==3 && m["c"]==nil && v.([]int)[0]==9
		}`},
		{"boxed", `type M map[int]any
		func run()bool{
			var n M; var z any=n
			if z==nil || z.(M)!=nil{return false}
			m:=M{1:"ok"}
			var a any=m
			if _,ok:=a.(map[int]any);ok{return false}
			a.(M)[2]=m
			delete(a.(M)[2].(M),1)
			return len(m)==1 && m[1]==nil
		}`},
		{"implicit", `type Item struct{ n int }
		func run()bool{
			zero:=map[int]*struct{}{0:{}}
			if zero[0]==nil || zero[1]!=nil{return false}
			items:=map[int]*Item{0:{n:1},1:&Item{2},2:nil}
			x,ok:=items[2]
			y,exists:=items[3]
			if x!=nil || !ok || y!=nil || exists{return false}
			a:=items[0]
			items[0].n++
			items[0],items[1]=items[1],items[0]
			delete(items,1)
			return a.n==2 && items[0].n==2 && a!=items[0] && len(items)==2
		}`},
		{"identity", `type S struct{n int}
		func run()bool{
			m:=map[*S]*S{{n:1}:{n:2},nil:{n:3}}
			for k,v:=range m {
				if k==nil{if v.n!=3{return false};continue}
				k.n+=5
				if m[k]!=v || m[&S{6}]!=nil || k.n!=6{return false}
				delete(m,k)
			}
			return len(m)==1 && m[nil].n==3
		}`},
		{"captured", `func makeMap()map[string]*int{
			x:=7
			return map[string]*int{"a":&x,"b":&x}
		}
		func run()bool{
			m:=makeMap()
			*m["a"]+=3
			var box any=m
			n:=box.(map[string]*int)
			return *n["b"]==10 && m["a"]==n["b"]
		}`},
		{"recursive", `type Tree map[string]*Tree
		func run()bool{
			tree:=Tree{"left":{"leaf":{}}}
			child:=(*tree["left"])["leaf"]
			(*child)["parent"]=&tree
			return (*child)["parent"]==&tree && len(*child)==1
		}`},
		{"containers", `func run()bool{
			arrays:=map[int]*[2]int{1:{3,4}}
			slices:=map[int]*[]int{2:{7}}
			v:=arrays[1][:]
			arrays[1][0]++
			*slices[2]=append(*slices[2],8)
			return v[0]==4 && (*slices[2])[1]==8
		}`},
		{"recover", `type Key struct{n int}
		func run()(ok bool){
			x:=4
			defer func(){m:=recover().(map[Key]*int);ok=m[Key{1}]==&x}()
			panic(map[Key]*int{{1}:&x})
		}`},
		{"record", `type Key struct{_ int; n int; next *Key}
		func run()bool{
			var p Key; m:=map[Key]int{Key{1,2,&p}:3};m[Key{2,2,&p}]++
			if len(m)!=1{return false}
			for k:=range m{k.n=10}
			x,ok:=m[Key{0,2,&p}]
			return ok && x==4
		}`},
		{"recordInAny", `type Item struct{ N int; K any}
		type S struct{ Item; A [2]int }
		func run()bool{
			s:=S{Item{1,2},[2]int{3,4}}
			m:=map[any]int{s:10}
			s.N=9
			for k:=range m{if k.(S).N!=1{return false}}
			return m[S{Item{1,2},[2]int{3,4}}]==10 && m[s]==0
		}`},
		{"deleteTuple", `func pair(m map[any]int)(map[any]int,int){return m,1}
		func run()bool{m:=map[any]int{1:3};delete(pair(m));return len(m)==0}`},
		{"valuesAndFlags", `func run()bool{
			m:=map[any]any{};var x any; x=123
			m["a"],m["b"]=x,9
			m["v"],m["ok"]=m["a"]
			if m["v"]!=123 || m["ok"]!=true{return false}
			clear(m)
			return len(m)==0
		}`},
		{"nan", `import "math"
		type N float64
		func run()bool{
			z:=N(math.NaN())
			m:=map[any]int{z:2}
			m[z]=4
			total:=0
			for k,v:=range m {if k==k{return false};total+=v}
			return total==6 && len(m)==2 && m[z]==0
		}`},
		{"shortComparison", `type F struct{N int; Box any}
		func run()bool{return any(F{1,[]int{}})!=any(F{2,[]int{}}) && any(F{1,func(){}})!=any(F{2,func(){}})}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tc.body, nil), "run")
			for _, n := range []int{1, 7, 1000} {
				f.Budget = n
				v, err := f.Call()
				for i := 0; i < 1000 && err == x.ErrBudget; i++ {
					v, err = f.Resume()
				}
				if err != nil || !v.Bool() {
					t.Fatalf("budget %d got %v %v", n, v.Interface(), err)
				}
			}
		})
	}
}

func TestInterfaceMapInvalidKeys(t *testing.T) {
	for _, src := range []string{
		"var m map[any]int;_=m[[]int{}]",
		"var m map[any]int;delete(m,[]int{})",
		"m:=map[any]int{};m[map[string]int{}]=1",
		"m:=map[any]int{};_=m[func(){}]",
		"type K struct{ V any };m:=map[any]int{};_=m[K{[]int{}}]",
		"var a any=map[string]int{};_=a==a",
	} {
		f := ixgotest.Func(t, ixgotest.Compile(t, "func run(){"+src+"}", nil), "run")
		if _, err := f.Call(); err == nil || (!strings.Contains(err.Error(), "unhashable") && !strings.Contains(err.Error(), "uncomparable")) {
			t.Fatalf("%s: %v", src, err)
		}
	}
}

func TestInterfaceMapSnapshot(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
	func run()(map[any]any,map[any]string,map[string]any){
		var nilmap map[any]string
		return map[any]any{nil:nil,1:true,"key":[]int(nil)},nilmap,map[string]any{"key":nil}
	}`, nil), "run")
	want := []any{map[any]any{nil: nil, 1: true, "key": []int(nil)}, map[any]string(nil), map[string]any{"key": nil}}
	if got := ixgotest.Call(t, f).Interface(); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestRecordMapHostBoundary(t *testing.T) {
	const src = `package main
	import "fmt"
	type K struct{N int}
	func run(){fmt.Println(map[K]int{K{1}:2})}`
	if _, err := compiler.Compile("key.go", src, x.Bindings{"fmt.Println": func(...any) (int, error) { return 0, nil }}); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatalf("unexpected compile result: %v", err)
	}
}

func TestPointerMapHostBoundary(t *testing.T) {
	p := ixgotest.Compile(t, `
		var slots map[int]*int
		func load()map[*int]string{return nil}
		func store(map[int]*int){}
	`, nil)
	i := ixgotest.New(t, p)
	if _, ok := i.Global("slots"); ok {
		t.Fatal("exposed pointer map")
	}
	for _, name := range []string{"load", "store"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatalf("host bound %s", name)
		}
	}
}
