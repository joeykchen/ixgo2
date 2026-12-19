package upstream

import (
	"go/constant"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/xgo/dql/reflects"
	dql "github.com/goplus/xgo/dql/xgo"
	enc "github.com/goplus/xgo/encoding/xgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const (
	dqlReflect = "github.com/goplus/xgo/dql/reflects"
	dqlXGo     = "github.com/goplus/xgo/dql/xgo"
	encXGo     = "github.com/goplus/xgo/encoding/xgo"
)

// Register only the real packages used by this query. XGoPackage lets
// the reference frontend resolve the overloaded attribute methods.
func init() {
	marker := func(path string) map[string]ixgo.UntypedConst {
		return map[string]ixgo.UntypedConst{"XGoPackage": {Typ: "untyped string", Value: constant.MakeString(path)}}
	}
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "reflects", Path: dqlReflect,
		UntypedConsts: map[string]ixgo.UntypedConst{"XGoPackage": {Typ: "untyped bool", Value: constant.MakeBool(reflects.XGoPackage)}},
		NamedTypes:    map[string]reflect.Type{"Node": reflect.TypeFor[reflects.Node](), "NodeSet": reflect.TypeFor[reflects.NodeSet]()},
	})
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "xgo", Path: dqlXGo, UntypedConsts: marker(dql.XGoPackage),
		NamedTypes: map[string]reflect.Type{"NodeSet": reflect.TypeFor[dql.NodeSet](), "File": reflect.TypeFor[dql.File]()},
		Funcs:      map[string]reflect.Value{"NodeSet_Cast": reflect.ValueOf(dql.NodeSet_Cast)},
	})
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "xgo", Path: encXGo, UntypedConsts: marker(enc.XGoPackage),
		AliasTypes: map[string]reflect.Type{"Object": reflect.TypeFor[enc.Object]()},
		Funcs:      map[string]reflect.Value{"New": reflect.ValueOf(enc.New)},
	})
}

// TestDqlXGo has no golden Go file. Let the two frontends lower its
// original XGo independently and compare the behavior of their main functions.
func TestReplayXGoDQL(t *testing.T) {
	frontend := xgoFrontends(t)
	inputs := scanCorpus(t).XGoInputs["dqlXGo"]
	if len(inputs) != 1 {
		t.Fatalf("expected one query, found %d", len(inputs))
	}
	reference, err := xgobuild.BuildFile(ixgo.NewContext(0), "main.xgo", inputs[0])
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"main.xgo": []byte(inputs[0])}
	runXGo(t, frontend(), files, "TestDqlXGo", string(reference), "echo\nprint\n")
}

// Keep the query predicates and yield callbacks in script bytecode.
// The finite input lets the adapter materialize each set at the host
// boundary. The native parser and DQL implementation own all node access.
func bindDQL(h ixgo2.Bindings) {
	bindErrorWrap(h)
	h[dqlReflect] = ixgo2.SourcePackage{"node.go": `package reflects
type Node = any`}
	h[dqlXGo] = ixgo2.SourcePackage{"node.go": `package xgo
import("query";"github.com/goplus/xgo/dql/reflects")
type File struct{ Doc any }
type NodeSet struct{ Val any }
func(f *File)XGo_Elem(name string)NodeSet{return NodeSet{query.Child([]any{f.Doc, name})}}
func(s NodeSet)XGo_Elem(name string)NodeSet{return NodeSet{query.Child([]any{s.Val, name})}}
func(s NodeSet)XGo_Child()NodeSet{return NodeSet{query.All(s.Val)}}
func(s NodeSet)Class()string{return query.Class(s.Val).(string)}
func(s NodeSet)XGo_Attr__0(k string)any{return query.Attr([]any{s.Val, k})}
func(s NodeSet)XGo_first()(reflects.Node,error){
 a:=query.First(s.Val).([]any)
 if a[1]!=nil{return nil,a[1].(error)}
 return a[0],nil
}
func(s NodeSet)XGo_Enum()func(func(NodeSet)bool){
 return func(yield func(NodeSet)bool){
  for _,x:=range query.Enum(s.Val).([]any){if !yield(NodeSet{x}){return}}
 }
}
func NodeSet_Cast(seq func(func(reflects.Node)bool))NodeSet{
 var items []any
 seq(func(n reflects.Node)bool{items=append(items,n);return true})
 return NodeSet{query.Cast(items)}
}
`}
	h[encXGo] = ixgo2.SourcePackage{"object.go": `package xgo
import("query";"github.com/goplus/xgo/dql/xgo")
type Object = *xgo.File
func New(s string)(Object,error){
 a:=query.New(s).([]any)
 if a[1]!=nil{return nil,a[1].(error)}
 return &xgo.File{a[0]},nil
}
`}
	h["query.New"] = func(x any) any { doc, err := enc.New(x.(string)); return []any{doc, err} }
	h["query.Child"] = func(v any) any {
		a := v.([]any)
		return a[0].(interface{ XGo_Elem(string) dql.NodeSet }).XGo_Elem(a[1].(string))
	}
	h["query.All"] = func(v any) any { return v.(dql.NodeSet).XGo_Child() }
	h["query.Class"] = func(v any) any { return v.(dql.NodeSet).Class() }
	h["query.Attr"] = func(v any) any { a := v.([]any); return a[0].(dql.NodeSet).XGo_Attr__0(a[1].(string)) }
	h["query.First"] = func(v any) any { node, err := v.(dql.NodeSet).XGo_first(); return []any{node, err} }
	h["query.Enum"] = func(v any) any {
		var nodes []any
		for node := range v.(dql.NodeSet).XGo_Enum() {
			nodes = append(nodes, node)
		}
		return nodes
	}
	h["query.Cast"] = func(v any) any {
		items := v.([]any)
		nodes := make([]reflects.Node, len(items))
		for i, item := range items {
			nodes[i] = item.(reflects.Node)
		}
		return dql.NodeSet_Cast(slices.Values(nodes))
	}
}
