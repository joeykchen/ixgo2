package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const parentFile = "panic_parent.go"

func parentSource(t *testing.T) string {
	t.Helper()
	srcs := scriptsFor(scanCorpus(t), "bytecode_test.go", "TestBytecodePanicParent", "main")
	if len(srcs) != 1 {
		t.Fatalf("got %d sources", len(srcs))
	}
	return srcs[0]
}

func checkParent(t *testing.T, src string, mode ixgo.Mode, load diagnosticLoader) {
	t.Helper()
	host := func() { panic("host failure") }
	p, err := compiler.CompileFiles(map[string]string{parentFile: src, "bound.go": "package main\nfunc Callback()func(){return Fail}"}, ixgo2.Bindings{"Fail": host})
	if err != nil {
		t.Fatal(err)
	}
	for n := range 3 {
		want := observeReference(t, "Run", mode, nil, []any{n, host}, load)
		if want.fault == "" || len(want.events) == 0 {
			t.Fatalf("Run(%d): missing reference panic", n)
		}
		for _, budget := range []int{limit, 1} {
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			cb, err := instructionCall(t, i, budget, "Callback")
			if err != nil {
				t.Fatal(err)
			}
			got := observeCandidate(t, i, "Run", budget, nil, []ixgo2.Value{ixgo2.Int(n), cb})
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("n=%d budget=%d ixgo=%+v ixgo2=%+v", n, budget, want, got)
			}
		}
	}
}

func TestReplayPanicParent(t *testing.T) {
	src := parentSource(t)
	for _, mode := range []ixgo.Mode{0, ixgo.EnableInstructionExecution, ixgo.EnableBytecodeDispatch} {
		checkParent(t, src, mode, func(ctx *ixgo.Context) (*ixgo.Interp, error) { return ctx.LoadInterp(parentFile, src) })
	}
}
