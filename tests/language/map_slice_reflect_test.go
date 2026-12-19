package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestRecursiveMapReflection(t *testing.T) {
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, `
    import "reflect"
    type Node struct{Next *Node; hidden string `+"`json:\"hidden\"`"+`; Links map[string][]*Node; C chan<- int; A [3]byte}
    type Alias = Node
    type Tree map[string][]Tree
    type Ref *Node
    type Edges []Ref
    type Left struct{Right *Right}
    type Right struct{Left *Left}
    type Box[T any] struct{Value T;Next *Box[T]}
    func fields()bool{
        var n Node
        t:=reflect.TypeOf(n)
        if t!=reflect.TypeOf(Alias{}) || t.Field(0).Type.Elem()!=t{return false}
        if t.Field(1).Tag.Get("json")!="hidden" || t.Field(1).IsExported(){return false}
        if t.Field(2).Type.Elem().Elem().Elem()!=t{return false}
        if t.Field(3).Type.Elem()!=reflect.TypeOf(1)||t.Field(4).Type.Elem()!=reflect.TypeOf(byte(0)){return false}
        tree:=reflect.TypeOf(Tree(nil))
        if tree.Elem().Elem()!=tree || reflect.TypeOf(Edges{}).Elem().Elem()!=t{return false}
        left:=reflect.TypeOf(Left{})
        if left.Field(0).Type.Elem().Field(0).Type.Elem()!=left{return false}
        b:=reflect.TypeOf(Box[int]{})
        return b!=reflect.TypeOf(Box[string]{}) && b.Field(1).Type.Elem()==b
    }
    func maps()bool{
        var n Node
        f:=reflect.ValueOf(&n).Elem().Field(2)
        if !f.IsNil()||f.Len()!=0{return false}
        n.Links=map[string][]*Node{"root":{&n}}
        if f.IsNil()||f.Len()!=1{return false}
        f=reflect.ValueOf(n).Field(2)
        m:=f.Interface().(map[string][]*Node)
        return f.Len()==1&&!f.IsNil()&&m["root"][0]==&n
    }
    `, nil), "fields", "maps")
}
