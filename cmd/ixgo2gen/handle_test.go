package main

import (
	"runtime"
	"slices"
	"testing"
	"weak"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects"
	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const objectPathAPI = "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"

func handlePrograms(t *testing.T, src string, b x.Bindings) []*x.Program {
	t.Helper()
	p := ixgotest.Compile(t, `import "`+objectPathAPI+`"`+"\n"+src, b)
	return []*x.Program{p, ixgotest.Rebind(t, p, b)}
}

func TestHandleCopy(t *testing.T) {
	const src = `
	type State struct{ item api.Item }
	var s State
	func rejected(p *api.Item,v any)(duplicate bool){
		defer func(){duplicate=recover()!=nil}()
		p.XgoAttach(v)
		return false
	}
	func run(a,b any)bool{
		s.item.XgoAttach(a)
		if !rejected(new(api.Item),a){return false}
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
	for _, pr := range handlePrograms(t, src, b) {
		if !ixgotest.Run(t, pr, "run", x.Any(new(api.Item)), x.Any(new(api.Item))).Bool() {
			t.Error("copy corrupted canonical handle")
		}
	}
}

func TestHandleLifetime(t *testing.T) {
	const src = `
	import "runtime"
	var kept api.Named
	func keep(){
		kept=api.Choose(nil,2)
		runtime.SetFinalizer(kept.(*api.Other),func(*api.Other){})
		runtime.SetFinalizer(kept.(*api.Other),nil)
	}
	func check() bool{return kept.Name()=="other"}
	func drop(){kept=nil}`
	b := objects.Bindings()
	var ref weak.Pointer[api.Other]
	b[objectPathAPI+".XgoChoose"] = x.HostFunc[func(any, int) any](func(f x.CallFrame) {
		// Avoid the tiny allocator sharing an allocation with unrelated values.
		item := &new([8]api.Other)[0]
		ref = weak.Make(item)
		f.SetAny(0, item)
	})
	for _, pr := range handlePrograms(t, src, b) {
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

// Alternate single instructions on the same instance. The host always
// returns the same pointer, even on two simultaneous cache misses.
func TestHandleInterleaving(t *testing.T) {
	const src = `
	var a,b *api.Other
	func first(){a=api.Choose(nil,2).(*api.Other)}
	func second(){b=api.Choose(nil,2).(*api.Other)}
	func same()bool{return a!=nil&&a==b}
	func race()bool{
		jobs:=make(chan *api.Other,16)
		for range 16 {go func(){jobs<-api.Choose(nil,2).(*api.Other)}()}
		first:=<-jobs
		for range 15 {if <-jobs!=first{return false}}
		return first!=nil
	}`
	b := objects.Bindings()
	item := new(api.Other)
	b[objectPathAPI+".XgoChoose"] = x.HostFunc[func(any, int) any](func(f x.CallFrame) { f.SetAny(0, item) })
	for _, pr := range handlePrograms(t, src, b) {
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
		if !ixgotest.Run(t, pr, "race").Bool() {
			t.Fatal("script workers lost identity")
		}
	}
}

func TestNativeValueSnapshots(t *testing.T) {
	const src = `
	func run(raw any) (any, any, any, any, any) {
		b := api.XgoWrapBatch(raw)
		ptr := b.XgoPtr()
		before := b.XgoNative()
		b.Append(2)
		grown := b.XgoNative()
		b.XgoClone()
		b.Clear()
		b.Append(9)
		var empty api.Batch
		return before, grown, b.XgoNative(), ptr, empty.XgoNative()
	}
	func invalid() any { return api.XgoWrapBatch("not a batch").XgoNative() }
	`
	for _, p := range handlePrograms(t, src, objects.Bindings()) {
		i := ixgotest.New(t, p)
		run := ixgotest.Bind(t, i, "run")
		for _, capacity := range []int{1, 2} {
			items := make([]int, 1, capacity)
			items[0] = 1
			v := ixgotest.Call(t, run, x.Any(api.Batch{Items: items})).Results()
			first := v[0].Interface().(api.Batch).Items
			next := v[1].Interface().(api.Batch).Items
			clone := v[2].Interface().(api.Batch).Items
			watch := v[3].Interface().(*api.Batch)
			if !slices.Equal(first, []int{1}) || !slices.Equal(next, []int{1, 2}) || (&first[0] == &next[0]) != (capacity > 1) {
				t.Fatalf("unexpected append with capacity %d: %v -> %v", capacity, first, next)
			}
			if !slices.Equal(clone, []int{9}) || len(watch.Items) != 1 || &watch.Items[0] != &clone[0] {
				t.Fatal("clone lost its watcher", clone, watch)
			}
			if v[4].Interface().(api.Batch).Items != nil {
				t.Fatal("uninitialized batch did not produce its zero value")
			}
		}
		if _, err := ixgotest.Bind(t, i, "invalid").Call(); err == nil {
			t.Fatal("invalid native value escaped type checking")
		}
	}
}

func TestNativeValueWriteback(t *testing.T) {
	const src = `
	var b api.Batch
	func watch(raw any) any { b = api.XgoWrapBatch(raw); return b.XgoPtr() }
	func direct(fn any) { b.Edit(fn) }
	func frame(fn any) { b.EditResult(fn) }
	func alias(fn any) { b.EditWith(&b, fn) }
	func distinct(fn any) { var other api.Batch; b.EditWith(&other, fn) }
	func read() any { return b.XgoNative() }
	`
	for _, p := range handlePrograms(t, src, objects.Bindings()) {
		for _, tt := range []struct {
			method string
			live   bool
		}{{"direct", false}, {"frame", false}, {"alias", true}, {"distinct", true}} {
			for _, action := range []string{"return", "panic", "abort"} {
				i := ixgotest.New(t, p)
				raw := x.Any(api.Batch{Items: []int{1}})
				ptr := ixgotest.Invoke(t, i, "watch", raw).Interface().(*api.Batch)
				after := func() {}
				switch action {
				case "abort":
					after = i.Abort
				case "panic":
					after = func() { panic("stop") }
				}
				_, err := ixgotest.Bind(t, i, tt.method).Call(x.Any(after))
				if (err != nil) != (action == "panic") {
					t.Fatalf("%s %s: %v", tt.method, action, err)
				}
				// All paths share the element. Only a live receiver keeps the new
				// slice header when the call stops before the script writeback.
				want := []int{2, 3}
				if !tt.live && action != "return" {
					want = want[:1]
				}
				check := func(source string, got api.Batch) {
					if !slices.Equal(got.Items, want) {
						t.Fatalf("%s %s %s = %v, want %v", tt.method, action, source, got.Items, want)
					}
				}
				check("watch", *ptr)
				if action != "abort" {
					check("read", ixgotest.Invoke(t, i, "read").Interface().(api.Batch))
				}
			}
		}
	}
}

func BenchmarkNativeValueRead(b *testing.B) {
	p := ixgotest.Compile(b, `import "`+objectPathAPI+`"
		func read(raw any) any { return api.XgoWrapBatch(raw).XgoNative() }
	`, objects.Bindings())
	read := ixgotest.Bind(b, ixgotest.New(b, p), "read")
	v := x.Any(api.Batch{Items: []int{1, 2}})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := read.Call(v); err != nil {
			b.Fatal(err)
		}
	}
}
