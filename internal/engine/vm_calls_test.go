package engine

import "testing"

func TestCanSkipCallObserverGate(t *testing.T) {
	fn := &Function{Name: "watched", ID: 0}
	i := &Instance{}
	f := &Func{}
	f.state.Instance = i
	if !f.canSkipCall(fn) {
		t.Fatal("unobserved call was rejected without an instance program")
	}

	program := newProgram(Code{Funcs: []*Function{fn}})
	fn.Module = program
	i.program = program
	i.SetFuncHookFor([]string{"other"}, func(DebugInfo) {}, func(DebugInfo) {})
	if !f.canSkipCall(fn) {
		t.Fatal("unwatched call was rejected")
	}
	i.SetFuncHookFor([]string{"watched"}, func(DebugInfo) {}, func(DebugInfo) {})
	if f.canSkipCall(fn) {
		t.Fatal("watched call was skipped")
	}
}

// A closure can outlive the program that assigned its function IDs.
func TestFilteredShortcutTargets(t *testing.T) {
	helper := &Function{Name: "helper", ID: 1}
	caller := &Function{Name: "caller"}
	caller.FastKind = fastHostLeaf
	caller.HostLeaf = &hostLeaf{target: helper}
	plain := hostChain{last: hostLeaf{target: caller}}
	caller.fusedCalls = &fusedCalls{chains: []hostChain{
		{last: hostLeaf{target: helper}},
		{setter: &fieldSetter{target: caller, guardFn: helper}},
		{last: hostLeaf{target: caller, guardFn: helper}},
		{first: &hostLeaf{target: caller, guardFn: helper}, last: plain.last},
	}}
	p := newProgram(Code{Funcs: []*Function{caller, helper}})
	caller.Module, helper.Module = p, p
	foreign := newProgram(Code{Funcs: []*Function{{Name: "other"}}})
	for _, program := range []*Program{p, foreign} {
		i := &Instance{program: program}
		f := new(Func)
		f.state.Instance = i
		i.SetFuncHookFor([]string{"helper"}, func(DebugInfo) {}, nil)
		if !i.hooks.watches(&Function{Name: "helper", Module: program, nativeCallback: true}) {
			t.Fatal("native callback reused a script function ID")
		}
		if i.hooks.watches(caller) || f.canSkipCall(caller) || !f.unobserved(caller, &plain) {
			t.Fatalf("incorrect shortcut visibility for local=%v", program == p)
		}
		for j := range caller.chains {
			if f.unobserved(caller, &caller.chains[j]) {
				t.Fatalf("chain %d hid helper, local=%v", j, program == p)
			}
		}
		i.SetFuncHookFor([]string{"unused"}, nil, func(DebugInfo) {})
		if !f.canSkipCall(caller) || !f.unobserved(caller, &caller.chains[0]) {
			t.Fatal("stale selection")
		}
		i.SetDebug(func(DebugInfo) {})
		if f.canSkipCall(caller) || f.unobserved(caller, &caller.chains[0]) {
			t.Fatal("shortcut bypassed debugger")
		}
	}
}

func TestPointerBoxIdentity(t *testing.T) {
	i, t1 := new(Instance), &DynamicType{Kind: PointerKind}
	src := Slot{X: new(Slot), I: 1}
	dst := t1.box(i, src)
	original := dst.X
	for _, other := range []Slot{{X: src.X, I: 2}, {X: new(Slot), I: 1}, {X: []int{1}, I: 1}, {}} {
		if t1.reusePointer(i, &dst, &other) {
			t.Fatalf("reused %T at %d", other.X, other.I)
		}
	}
	t2 := *t1
	if t2.reusePointer(i, &dst, &src) || t1.reusePointer(new(Instance), &dst, &src) {
		t.Fatal("box crossed a type or instance boundary")
	}
	if !t1.reusePointer(i, &dst, &src) || dst.X != original {
		t.Fatal("lost pointer identity")
	}
}
