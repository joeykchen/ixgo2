package language_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const nodeScript = `
 type Node struct{Next *Node; Name string; Links map[string][]*Node}
 type Alias = Node
 type Other struct{*Node}
 type I interface{Push(int,...string)*Node}
 func(n *Node)Push(x int,rest ...string)*Node{
    n.Links[rest[0]]=append(n.Links[rest[0]],n.Next)
    return n.Links[rest[0]][x]
 }
 func graph()bool{
    var root Node
    if root.Links!=nil||root.Links["missing"]!=nil{return false}
    if _,ok:=root.Links["missing"];ok{return false}
    child:=&Node{Name:"leaf",Next:&root}
    root.Next=child
    root.Links=map[string][]*Alias{"nil":nil,"empty":{},"edges":{&root,nil}}
    if a,ok:=root.Links["nil"];!ok||a!=nil{return false}
    if a,ok:=root.Links["empty"];!ok||a==nil{return false}
    cp:=root
    var i I=Other{&root}
    if i.Push(2,"edges")!=child{return false}
    cp.Links["edges"][1]=child
    p:=&root.Links["edges"][0]
    *p=child
    for key,values:=range cp.Links{
        if key=="edges"&&len(values)==3{values[0].Name="changed"}
    }
    if root.Links["edges"][1].Next!=&root||cp.Links["edges"][0].Name!="changed"{return false}
    var ids any=root.Links
    if _,ok:=ids.(map[string][]*Other);ok{return false}
    edges:=ids.(map[string][]*Alias)
    delete(edges,"edges")
    return len(root.Links)==2&&len(child.Name)==7
 }
 func headers()bool{
    data:=make([]int,1,4)
    m:=make(map[int][]int)
    m[1]=data
    m[2]=append(m[1],3)
    if len(m[1])!=1||len(m[2])!=2||data[:2][1]!=3{return false}
    m[1][0]=2
    if m[2][0]!=2{return false}
    clear(m)
    return len(m)==0&&data[0]==2
 }
 type Tree map[string][]Tree
 type A map[int][]B
 type B map[int][]A
 func cycle()bool{
    m:=Tree{"sub":{{}}}
    m["sub"][0]["back"]=[]Tree{m}
    m["sub"][0]["back"][0]["new"]=nil
    a:=A{1:{{}}}
    a[1][0][2]=[]A{a}
    return len(m)==2&&len(a[1][0][2][0][1])==1
 }
 func nilWrite()(ok bool){
    defer func(){ok=recover()!=nil}()
    var m map[string][]*Node
    m["x"]=nil
    return
 }
`

func TestMapSliceValues(t *testing.T) {
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, nodeScript, nil), "graph", "headers", "cycle", "nilWrite")
}

func TestMapSliceBoundary(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 type Node struct{ Links map[string][]*Node }
 var links map[string][]*Node
 func provide() map[string][]*Node{return links}
 func consume(map[int][]int){}
 func export()any{return links}
 `, nil))
	if _, ok := i.Global("links"); ok {
		t.Fatal("exposed script map")
	}
	if err := i.SetGlobal("links", x.Any(nil)); err == nil {
		t.Fatal("replaced script map")
	}
	for _, name := range []string{"provide", "consume"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatal("bound", name)
		}
	}
	if _, err := ixgotest.Bind(t, i, "export").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatal(err)
	}
	if _, err := compiler.Compile("s.go", `package main;import "fmt";func f(){fmt.Print(map[string][]*int{})}`, x.Bindings{"fmt.Print": func(...any) (int, error) { return 0, nil }}); err == nil {
		t.Fatal("passed map to host")
	}
}
