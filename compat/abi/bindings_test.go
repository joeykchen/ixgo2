package abi_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compat/abi"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTypeIdentity(t *testing.T) {
	const src = `package main
 import "github.com/goplus/ixgo/x/abi"
 type Named int
 type Alias = int
 func run() bool {
  i:=abi.TypeFor[int]()
  p:=abi.TypeFor[Named]()
  x:=[]byte{1}; abi.Escape(x)[0]=3
  var a=make(chan *abi.Type,2)
  go func(){a<-abi.TypeFor[string]()}()
  go func(){a<-abi.TypeFor[string]()}()
  return i==abi.TypeFor[Alias]() && p!=i && i!=nil && i.Size()==8 && i.Align()==8 &&
   i.Kind().String()=="int" && i.Kind()==abi.Int && p.Kind()==abi.Int && abi.TypeFor[*int]().Kind()==abi.Pointer &&
   abi.TypeFor[struct{ X byte; Y int }]().Size()==16 && x[0]==3 && <-a==<-a
 }`
	p, err := compiler.Compile("main.go", src, abi.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, abi.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range []*x.Program{p, q} {
		i, err := pr.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("run")
		if err != nil {
			t.Fatal(err)
		}
		f.Budget = 1
		v, err := f.Call()
		for j := 0; err == x.ErrBudget && j < 10000; j++ {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}
