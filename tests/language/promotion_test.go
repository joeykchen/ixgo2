package language_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNestedRecordValues(t *testing.T) {
	p := ixgotest.Compile(t, `
  type Leaf struct{N int; A [2]int; S []int}
  type Branch struct{Leaf}
  type Tree struct{Branch; Other Leaf}
  var g Tree
  func modify(t Tree) (int,int) {
   t.N++
   t.A[0]++
   t.S[0]++
   return t.N,t.Leaf.A[0]
  }
  func run()(int,int,int,int,int,int){
   var local Tree
   local.N=3
   local.A[0]=4
   local.S=[]int{5}
   g=Tree{Branch:local.Branch, Other:local.Leaf}
   local.N=8
   local.A[0]=9
   n,a:=modify(g)
   g.Other.N++
   return g.N,g.A[0],g.S[0],n,a,g.Other.N
  }
  func inc()int {g.A[1]++;return g.A[1]}
 `, nil)
	want := []any{3, 4, 6, 4, 5, 4}
	for range 2 {
		i := ixgotest.New(t, p)
		if got := ixgotest.Invoke(t, i, "inc").Int(); got != 1 {
			t.Fatalf("shared zero array: %d", got)
		}
		if got := ixgotest.Invoke(t, i, "run").Interface(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
}

func TestPromotedFieldIdentity(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
  type A struct{X int}
  type B struct{Y int}
  type C struct{A; *B}
  type D struct{C}
  func get(d *D)*int{return &d.X}
  func run() bool {
   d:=D{C{A{1},&B{2}}}
   px,py:=get(&d),&d.Y
   if px!=&d.C.A.X || py!=&d.C.B.Y || px==py{return false}
   before:=d
   d.C=C{A{3},&B{4}}
   *px++
   *py++
   if d.X!=4||d.Y!=4||before.X!=1||before.Y!=3{return false}
   d=D{}
   *px=8
   return d.C.A.X==8&&d.B==nil&&py==&before.Y
  }
 `, nil), "run")
	f.Budget = 1
	got, err := f.Call()
	for errors.Is(err, x.ErrBudget) {
		got, err = f.Resume()
	}
	if err != nil || !got.Bool() {
		t.Fatalf("field alias: %v, %v", got.Interface(), err)
	}
}

func TestPromotedMethods(t *testing.T) {
	f := ixgotest.Func(t, ixgotest.Compile(t, `
  type A struct{X int}
  func (a A) Value()int {a.X++;return a.X}
  func (a *A) Addr()*A{return a}
  type B struct{Y int}
  func (b *B) Add(){b.Y++}
  func (b B) Read()int{return b.Y}
  type C struct{A;*B}
  type D struct{C}
  var d=D{C{A{1},&B{2}}}
  var calls int
  func ptr()*D {calls++;return &d}
  func copyD()D {calls++;return d}
  func run()bool{
   if ptr().Addr()!=&d.C.A||copyD().Value()!=2||d.X!=1{return false}
   copyD().Add()
   if ptr().Read()!=3 || d.Y!=3{return false}
   var local D
   p:=local.Addr()
   p.X=9
   return local.X==9 && calls==4
  }
 `, nil), "run")
	if !ixgotest.Call(t, f).Bool() {
		t.Fatal("incorrect promoted receiver")
	}
}
