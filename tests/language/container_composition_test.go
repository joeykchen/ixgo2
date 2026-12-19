package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestContainerComposition(t *testing.T) {
	const src = `
 type Code int
 type Row [2]Code
 type Matrix [2]Row
 type Node struct { Data [2][2]Row; Links [1][]Node }
 var g [2]Matrix
 var entry Node
 var queue [1]chan Row
 var refs [1][]int
 func arrays()bool{
    a:=[2][3]int{}
    a[1][2]=42
    before:=a
    p:=&a[1][2]
    a=[2][3]int{{1,2},{3,4,5}}
    if *p!=5||before[1][2]!=42{return false}
    g[1][0][1]=4
    entry.Data[1][0]=Row{1,2}
    return g[0][0][1]==0 && entry.Data[1][0][1]==2 && entry.Data[0][0][1]==0
 }
 func snapshot()bool{
    a:=[1][1]int{{3}}
    a[0][0]++
    b:=a
    ch:=make(chan [1][1]int,1)
    ch<-a
    a[0][0]++
    return b[0][0]==4&&(<-ch)[0][0]==4&&a[0][0]==5
 }
 func slices()bool{
    a:=make([][2]int,1,2)
    a[0][1]=42
    a=append(a,a[0])
    p:=&a[0][1]
    a[1][1]++
    copy(a,a[1:])
    if *p!=43 || a[0]!=a[1]{return false}
    b:=append([][2]int{{1}},a...)
    clear(a)
    return *p==0 && b[1][1]==43 && b[2][1]==43
 }
 func mapKeys()bool{
    x:=[2]int{1,2}
    m:=map[[2]int]int{x:42}
    x[1]++
    for key,v:=range m{if key[1]!=2||m[key]!=42||v!=42{return false};delete(m,key)}
    c:=make(chan int)
    channels:=map[chan int]int{c:42,nil:5}
    for key,v:=range channels{if channels[key]!=v{return false}}
    return channels[c]==42 && channels[nil]==5 && len(m)==0
 }
 func comparison()bool{
    a:=Matrix{{42}}
    edge:=map[Matrix]Row{a:{8}}
    v:=any(a)
    b:=a
    b[1][0]=5
    if b==a || v!=any(a) || v.(Matrix)!=a || edge[a][0]!=8 || edge[b][0]!=0{return false}
    if _,ok:=any(Row{1}).([2]int);ok{return false}
    if _,ok:=any([2]Code{}).([2]int);ok{return false}
    zero,ok:=any(3).(Matrix)
    return !ok&&zero==Matrix{} && map[[2]Code]int{{42}:7}[[2]Code{42}]==7
 }
 func references()bool{
    s:=[2][]int{{42}}
    m:=[2]map[int]int{{1:42}}
    ch:=[2]chan int{make(chan int,1)}
    ch[0]<-42
    if s[0][0]!=42||m[0][1]!=42||<-ch[0]!=42 || ch[1]!=nil{return false}
    x:=s
    x[0][0]++
    refs[0]=s[0]
    return refs[0][0]==43 && map[[2]chan int]int{ch:9}[ch]==9
 }
 func mapValues()bool{
    a:=[2]int{42}
    m:=map[int][2]int{1:a}
    a[0]=8
    v,ok:=m[1]
    if !ok||v[0]!=42{return false}
    v[0]++
    missing,ok:=m[0]
    return !ok && missing==[2]int{} && m[1][0]==42 && m[0][0]==0
 }
 func channels()bool{
    queue[0]=make(chan Row,1)
    a:=Row{42}
    queue[0]<-a
    a[0]++
    if (<-queue[0])[0]!=42{return false}
    close(queue[0])
    zero,ok:=<-queue[0]
    if ok || zero!= (Row{}){return false}
    select{case v:=<-queue[0]:return v[1]==0; default:return false}
 }
 func generic[T any](v ...T) T { return v[0] }
 func complexNumbers()bool{
    c:=[]complex64{42+2i}
    v:=[2]complex128{complex128(c[0])}
    var u any=generic[chan [][]complex64](nil)
    if _,ok:=u.(chan [][]complex64);!ok{return false}
    s:=map[int][][]complex64{1:{c}}
    return generic(c...)==42+2i && generic(v[0])==42+2i && generic(s[1][0])[0]==42+2i
 }
 `
	p := ixgotest.Compile(t, src, nil)
	for _, pr := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckPredicates(t, pr, "arrays", "snapshot", "slices", "mapKeys", "comparison", "references", "mapValues", "channels", "complexNumbers")
	}
}
