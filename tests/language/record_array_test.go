package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestRecordArrays(t *testing.T) {
	const src = `
    type S struct{N int; A [2]int}
    type Pair [2]S
    type Outer struct{Rows Pair}
    var global [128]S
    func increment(v Pair) Pair{v[0].N++;return v}
    func value()bool{
        a:=[...]S{{N:1},{N:2}}
        a[0].N++
        b:=a
        b[0].N=5
        if a[0].N!=2{return false}
        a[1]=S{N:4}
        c:=increment(a)
        if a[0].N!=2||c[0].N!=3||a[1].N!=4{return false}
        total:=0
        for i,v:=range a {
            if i==0{a[1].N=10}
            total+=v.N
        }
        return total==6 && a[1].N==10
    }
    func zero()bool{
        var a Pair
        a[0].A[0]=7
        if a[1].A[0]!=0 || global[127].N!=0{return false}
        ptrs:=make([]*S,len(global))
        for i:=range ptrs{ptrs[i]=&global[i]}
        p:=&ptrs[127].N
        global[127]=S{N:3}
        if *p!=3||ptrs[0].N!=0{return false}
        global=[128]S{127:{N:9}}
        return *p==9 && &global[127]==ptrs[127]
    }
    func nested()bool{
        var o Outer
        inner:=o.Rows[1].A[:]
        p:=&o.Rows[1].N
        o=Outer{Rows:Pair{1:{N:4,A:[2]int{5,6}}}}
        if *p!=4||inner[0]!=5{return false}
        before:=o
        o.Rows[1].A[0]=9
        return before.Rows[1].A[0]==5 && inner[0]==9
    }
    func conversion()bool{
        s:=[]S{{N:1},{N:2},{N:3}}
        v:=Pair(s)
        p:=(*Pair)(s)
        q:=(*Pair)(s)
        p[1].N++
        if p!=q || s[1].N!=3 || v[1].N!=2{return false}
        *q=Pair{{N:4}}
        if s[0].N!=4 || s[1].N!=0 || s[2].N!=3{return false}
        return (*[0]S)([]S(nil))==nil && (*[0]S)([]S{})!=nil
    }
    func compare()bool{
        a:=Pair{{N:1}}
        var x any=a
        b:=x.(Pair)
        b[0].N=2
        if a==b || x!=any(a) || any(b)==x{return false}
        z,ok:=any(1).(Pair)
        if ok||z!=(Pair{}){return false}
        m:=map[any]int{a:2,b:3}
        return m[a]==2 && m[b]==3 && Outer{Rows:a}!=Outer{Rows:b}
    }
 `
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, src, nil), "value", "zero", "nested", "conversion", "compare")
}
func TestRecordArrayBoundaries(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `type S struct{X int}; var items [2]S;func get()[2]S{return items}`, nil))
	if _, ok := i.Global("items"); ok {
		t.Fatal("exposed array")
	}
	if _, err := i.Bind("get"); err == nil {
		t.Fatal("bound record array")
	}
	if _, err := compiler.Compile("s.go", `package main;type Big struct{X [65535]int};var xs [65535]Big`, nil); err == nil {
		t.Fatal("accepted oversized array")
	}
}
