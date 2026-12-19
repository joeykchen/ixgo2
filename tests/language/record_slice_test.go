package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestRecordSlices(t *testing.T) {
	const src = `
    type Inner struct{N int}
    type S struct{ Inner; A [2]int; Ref []int; Next []S }
    func (s *S) Bump(){s.N++}
    func collect(xs ...S) []S{return xs}
    func zero()bool{
        type C struct{x []struct{a int}}
        var c C
        c.x=make([]struct{a int},0,3)
        c.x=c.x[:2]
        c.x[1].a=4
        a:=[]S{3:{Next:[]S{{Inner:Inner{2}}}}}
        a[0].Bump()
        return c.x[0].a==0 && c.x[1].a==4 && a[0].N==1 && a[1].N==0 && a[2].A==[2]int{} && a[3].Next[0].N==2
    }
    func aliases()bool{
        s:=S{Inner:Inner{1},A:[2]int{2},Ref:[]int{3}}
        a:=collect(s,s)
        a[0].Bump()
        a[0].A[0]=5
        a[0].Ref[0]++
        if s.N!=1||s.A[0]!=2||s.Ref[0]!=4 || a[1].A[0]!=2{return false}
        p:=&a[1].N
        q:=&a[1]
        view:=a[1].A[:]
        a[1]=a[0]
        if *p!=2||q!=&a[1]||view[0]!=5{return false}
        clear(a[1:])
        return *p==0 && view[0]==0 && q.Ref==nil && a[0].A[0]==5
    }
    func growth()bool{
        a:=make([]S,1,3)
        a[0].N=4
        p:=&a[0]
        view:=a[:3]
        b:=append(a,a[0],a[0])
        b[1].N++
        if p!=&b[0]||view[1].N!=5 || b[2].N!=4{return false}
        c:=append(b,b...)
        if p==&c[0]{return false}
        c[0].N=20
        c[1].N++
        if p.N!=4 || c[3].N!=4 || c[4].N!=5 || b[1].N!=5{return false}
        if copy(c[1:],c)!=5||c[1].N!=20||c[2].N!=6{return false}
        c[0].N=0
        for _,v:=range c{v.N+=10}
        return c[1].N==20&&collect()==nil
    }
    func identity()bool{
        var x any=[]S(nil)
        if x==nil||x.([]S)!=nil{return false}
        if _,ok:=x.([]Inner);ok{return false}
        var y any=[]S{{}}
        y.([]S)[0].Bump()
        return y.([]S)[0].N==1
    }
    func tooMany() (failed bool) {
        defer func(){failed=recover()!=nil}()
        _=make([]S,0,1<<20)
        return
    }
 `
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, src, nil), "zero", "aliases", "growth", "identity", "tooMany")
}

func TestRecordSequenceBoundary(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `type S struct{X int};var data []S;func get()[]S{return data};func set([]S){}`, nil))
	if _, ok := i.Global("data"); ok {
		t.Fatal("exposed record slots")
	}
	for _, name := range []string{"get", "set"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatal("bound", name)
		}
	}
}

func TestEmptyRecordSnapshots(t *testing.T) {
	const src = `
	type Marker struct{}
	func (m Marker) Addr() *Marker { return &m }
	type State struct { Marker; N int }
	func (s State) Addr() *int { s.N++; return &s.N }
	func check() bool {
		var a [0]State
		if a[:]==nil {return false}
		var m Marker
		var v any=m
		if m.Addr()==nil || v==nil {return false}
		s:=State{N:2}
		f:=s.Addr
		p:=f()
		s.N=9
		q:=f()
		*p=5
		return p!=q && *q==3 && s.N==9 && s.Marker.Addr()!=nil
	}
    `
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, src, nil), "check")
}
