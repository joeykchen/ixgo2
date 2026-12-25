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
