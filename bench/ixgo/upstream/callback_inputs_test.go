package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type callbackInput struct {
	name   string
	index  int
	inputs []int
	host   any
	trace  []int
	fault  string
	value  ixgo2.Value
}

func (h *callbackInput) wrap(call func([]ixgo2.Value) (any, error), o *outcome) func([]ixgo2.Value) (any, error) {
	return func(args []ixgo2.Value) (any, error) {
		h.trace, h.fault = h.trace[:0], ""
		v, err := call(slices.Insert(args, h.index, h.value))
		o.Values = append(o.Values, fmt.Sprintf("callback=%v", h.trace))
		return v, err
	}
}

func (h *callbackInput) panicked(v any) bool { return h != nil && h.fault != "" && h.fault == v }

func (h *callbackInput) record(n int) { h.trace = append(h.trace, n) }

func (h *callbackInput) fail() {
	h.record(1)
	h.fault = "host failure"
	panic(h.fault)
}

// Supply one synchronous native callback, optionally paired with an integer.
// Multiple results cross the function-value boundary as a single call.
func callbackEntries(fn *ast.FuncDecl, p probe) []probe {
	list := fn.Type.Params
	if list.NumFields() != len(list.List) || len(list.List) > 2 {
		return nil
	}
	// A detached goroutine could outlive this call's private trace.
	for n := range ast.Preorder(fn.Body) {
		if _, ok := n.(*ast.GoStmt); ok {
			return nil
		}
	}
	var args [2]string
	for j, param := range list.List {
		args[j] = types.ExprString(param.Type)
	}
	if len(list.List) == 2 {
		p.params = []string{"int"}
	}
	if args == [2]string{"int", "func()"} {
		// Separate instances keep a panic on the first input from hiding
		// bounds and host failures on the remaining inputs.
		var probes []probe
		for n := range 3 {
			h := &callbackInput{index: 1, inputs: []int{n}}
			h.host = h.fail
			p.hook = h
			p.variant = fmt.Sprintf("[%d]", n)
			probes = append(probes, p)
		}
		return probes
	}
	h := &callbackInput{inputs: []int{0, 1, 3, 3}}
	switch args {
	case [2]string{"int", "func(int)"}:
		h.index, h.host = 1, h.record
	case [2]string{"func(int) int", "int"}:
		h.host = func(v int) int { h.record(v); return v + 1 }
	case [2]string{"func(int) (int, int)", "int"}:
		h.host = func(v int) (int, int) { h.record(v); return v, v + 1 }
	case [2]string{"func() int", ""}:
		h.host = func() int { h.record(1); return 42 }
	default:
		return nil
	}
	p.hook = h
	return []probe{p}
}

func TestCallbackScope(t *testing.T) {
	const src = "package main;func launch(n int,f func(int)){go f(n)}"
	if ps := entries(src); len(ps) != 0 {
		t.Fatalf("detached callback: %v", ps)
	}
}

func TestReplayCallbackInputs(t *testing.T) {
	report := scanCorpus(t)
	parent := replay(mainScript(t, report, "bytecode_test.go", "TestBytecodePanicParent"), report)
	if len(parent.Calls) != 3 {
		t.Fatalf("%+v", parent)
	}
	for j, trace := range []string{"callback=[]", "callback=[]", "callback=[1]"} {
		c := parent.Calls[j]
		if c.Status != "panic_match" || !slices.Equal(c.Fast.Values, []string{trace}) {
			t.Errorf("%+v", c)
		}
	}
	for test, trace := range map[string]string{
		"TestExecutionTrackerGoroutinesOnSameLine": "callback=[1]",
		"TestExecutionStackSameLineRecursion":      "callback=[3 2 1 0]",
	} {
		r := replay(mainScript(t, report, "execution_test.go", test), report)
		if r.Status != "match" || len(r.Calls) != 1 || !slices.Contains(r.Calls[0].Reference.Values, trace) {
			t.Errorf("%+v", r)
		}
	}
}
