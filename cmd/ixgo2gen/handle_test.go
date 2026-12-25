package main

import (
	"runtime"
	"testing"
	"weak"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects"
	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const objectPathAPI = "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
const objectImport = "import \"" + objectPathAPI + "\"\n"

func TestHandleCopy(t *testing.T) {
	const src = objectImport + `
 type State struct{ item api.Item }
 var s State
 func run(a,b any)bool{
  s.item.XgoAttach(a)
  q:=s.item
  s.item=api.Item{}
  recovered:=q.Self()
  if recovered==&s.item || recovered.XgoNative()!=a{return false}
  s.item.XgoAttach(b)
  q=s.item
  q.XgoAttach(nil)
  if s.item.Self()!=&s.item{return false}
  *recovered=s.item
  if recovered.Self()!=&s.item{return false}
  recovered.XgoAttach(a)
  return recovered.Self()==recovered && s.item.Self()==&s.item
 }`
	b := objects.Bindings()
	p := ixgotest.Compile(t, src, b)
	for _, pr := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Run(t, pr, "run", x.Any(new(api.Item)), x.Any(new(api.Item))).Bool() {
			t.Error("copy corrupted canonical handle")
		}
	}
}

func TestHandleLifetime(t *testing.T) {
	const src = objectImport + `
 var kept api.Named
 func keep(){
  var item api.Item
  kept=api.Choose(&item,2)
 }
 func check() bool{return kept.Name()=="other"}
 func drop(){kept=nil}`
	b := objects.Bindings()
	var ref weak.Pointer[api.Other]
	b[objectPathAPI+".XgoChoose"] = x.HostFunc[func(any, int) any](func(f x.CallFrame) {
		item := &api.Other{ID: 42}
		ref = weak.Make(item)
		f.SetAny(0, item)
	})
	p := ixgotest.Compile(t, src, b)
	for _, pr := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, pr)
		ixgotest.Invoke(t, i, "keep")
		runtime.GC()
		if ref.Value() == nil || !ixgotest.Invoke(t, i, "check").Bool() {
			t.Fatal("lost live handle")
		}
		ixgotest.Invoke(t, i, "drop")
		for range 4 {
			runtime.GC()
		}
		if ref.Value() != nil {
			t.Error("unreachable handle retained by instance")
		}
		runtime.KeepAlive(i)
	}
}

func TestHandleInterleaving(t *testing.T) {
	const src = objectImport + `
 var a,b *api.Other
 func first(){a=api.Choose(nil,2).(*api.Other)}
 func second(){b=api.Choose(nil,2).(*api.Other)}
 func same()bool{return a!=nil&&a==b}`
	b := objects.Bindings()
	item := new(api.Other)
	b[objectPathAPI+".XgoChoose"] = x.HostFunc[func(any, int) any](func(f x.CallFrame) { f.SetAny(0, item) })
	p := ixgotest.Compile(t, src, b)
	for _, pr := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, pr)
		var pending []*x.Func
		for _, name := range []string{"first", "second"} {
			f := ixgotest.Bind(t, i, name)
			f.Budget = 1
			if _, err := f.Call(); err != x.ErrBudget {
				t.Fatal(err)
			}
			pending = append(pending, f)
		}
		for len(pending) != 0 {
			f := pending[0]
			pending = pending[1:]
			if _, err := f.Resume(); err == x.ErrBudget {
				pending = append(pending, f)
			} else if err != nil {
				t.Fatal(err)
			}
		}
		if !ixgotest.Invoke(t, i, "same").Bool() {
			t.Error("two wrappers for a single handle")
		}
	}
}
