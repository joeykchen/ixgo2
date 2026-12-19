package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageDynamicAggregate(t *testing.T) {
	p := ixgotest.Compile(t, `type Pair struct{ A int; _ bool; Label string }
 type Row struct{ P Pair; A [2]int; Items [2]Pair; V any }
 type List struct{ A []int }
 func run()bool{
    a:=Row{P:Pair{7,true,"x"},A:[2]int{1,3},Items:[2]Pair{{9,false,"z"}},V:8}
    b:=a
    b.P=Pair{7,false,"x"}
    var i any=a
    if i!=any(b){return false}
    m:=map[any]int{i:42}
    if m[b]!=42{return false}
    b.Items[0].A=10
    if i==any(b){return false}
    x,ok:=i.(Row)
    if !ok || x.Items[0].A!=9{return false}
    var other any=8
    y,ok:=other.(Row)
    if ok||y.Items[0].A!=0||y.A[1]!=0||y.P.A!=0{return false}
    z,ok:=other.([2]Pair)
    if ok||z[0].Label!="" {return false}
    var l any=List{[]int{42}}
    return l.(List).A[0]==42
 }
 func arrays()bool{
    a:=[2]Pair{{7,true,"x"}}
    b:=[2]Pair{{7,false,"x"}}
    i:=42
    c:=[2]*int{&i}
    d:=[2]any{c,a}
    return any(a)==any(b)&&any(c)==any(c)&&any(d)==any([2]any{c,b})
 }
 `, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		i := ixgotest.New(t, p)
		for _, name := range []string{"run", "arrays"} {
			if !ixgotest.Invoke(t, i, name).Bool() {
				t.Errorf("failed %s", name)
			}
		}
	}
}

func TestImageEqual(t *testing.T) {
	p := ixgotest.Compile(t, `type Pair struct { N int; _ int; X any }
 func run()bool{
    a:=Pair{7,1,8}
    b:=Pair{7,2,8}
    if a!=b || [2]Pair{a}!=[2]Pair{b}{return false}
    a.X=[]int{1}
    b.X=[]int{1}
    b.N=8
    if a==b{return false}
    return [2]any{1,a}!=[2]any{1,b} && [2]*Pair{&a}==[2]*Pair{&a}
 }
 func bad()bool{
    a:=Pair{7,1,[]int{1}}
    return a==a
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		i := ixgotest.New(t, p)
		if !ixgotest.Invoke(t, i, "run").Bool() {
			t.Fatal("aggregate equality")
		}
		if _, err := ixgotest.Bind(t, i, "bad").Call(); err == nil {
			t.Fatal("compared slice in interface field")
		}
	}
}

func TestImageInterfaceMethodValue(t *testing.T) {
	p := ixgotest.Compile(t, `type I interface { N()int }
 type T int
 func(t T)N()int{return int(t)}
 func run()(n int){
    defer func(){if recover()!=nil{n+=2}}()
    var a I=T(40)
    f:=a.N
    a=nil
    n=f()
    _=a.N
    n=-1
    return
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}
