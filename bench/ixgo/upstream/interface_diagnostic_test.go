package upstream

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayInterfaceDiagnostics(t *testing.T) {
	const nilPointer = "runtime error: invalid memory address or nil pointer dereference"
	report := scanCorpus(t)
	type entry struct{ name, message string }
	check := func(path, test, file string, flags ixgo.Mode, entries ...entry) {
		t.Helper()
		sources := scriptsFor(report, path, test, "main")
		if len(sources) != 1 {
			t.Fatal(test, "expected one source", len(sources))
		}
		p, err := compiler.Compile(file, sources[0], nil)
		if err != nil {
			t.Fatal(err)
		}
		load := func(ctx *ixgo.Context) (*ixgo.Interp, error) { return ctx.LoadInterp(file, sources[0]) }
		for _, tc := range entries {
			t.Run(test+"/"+tc.name, func(t *testing.T) {
				checkInterfaceDelivery(t, p, load, flags, tc.name, tc.message)
			})
		}
	}
	check("execution_test.go", "TestNilInterfaceInvokeDiagnostic", "nil_invoke.go", 0, entry{"Run", nilPointer})
	check("execution_test.go", "TestTypeAssertionDifferentScopesDiagnostic", "scoped_types.go", 0, entry{"Run", "types from different scopes"})
	check("instruction_test.go", "TestBytecodeNilMemoryDiagnostic", "nil_memory_diagnostic.go", 0, entry{"Run", nilPointer})
	check("instruction_test.go", "TestInstructionInvokeKnownBody", "invoke_body.go", 0, entry{"Nil", nilPointer})
	check("execution_test.go", "TestRuntimeInstructionOperands", "runtime_operands.go", ixgo.ExperimentalSupportGC,
		entry{"assertPanic", "interface conversion"}, entry{"assertNilPanic", "interface conversion"}, entry{"assertMethodPanic", "missing method Value"},
		entry{"assertCommaOK", ""}, entry{"assertNil", ""})
}

func checkInterfaceDelivery(t *testing.T, p *ixgo2.Program, load diagnosticLoader, flags ixgo.Mode, name, message string) {
	t.Helper()
	for _, replacement := range []error{nil, errors.New("replacement")} {
		want := observeReference(t, name, flags, replacement, nil, load)
		if len(want.events) == 0 {
			t.Fatal("missing reference callback")
		}
		switch {
		case message == "":
			if want.value != 42 || want.fault != "" {
				t.Fatal(want)
			}
		case replacement != nil:
			if want.fault != replacement.Error() {
				t.Fatal(want)
			}
		case !strings.Contains(want.fault, message):
			t.Fatal(want)
		}
		for _, mode := range []ixgo.Mode{ixgo.EnableInstructionExecution, ixgo.EnableBytecodeDispatch} {
			if got := observeReference(t, name, flags|mode, replacement, nil, load); !reflect.DeepEqual(got, want) {
				t.Fatalf("ixgo mode=%d got=%v expected=%v", mode, got, want)
			}
		}
		for _, budget := range []int{limit, 1} {
			if got := candidateDelivery(t, p, name, budget, replacement, nil); !reflect.DeepEqual(got, want) {
				t.Fatalf("budget=%d replacement=%v ixgo=%v ixgo2=%v", budget, replacement, want, got)
			}
			if replacement != nil || want.fault == "" {
				continue
			}
			// The unobserved path must report the same fault and call site.
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			_, err = instructionCall(t, i, budget, name)
			var pe *ixgo2.PanicError
			first := want.events[0]
			if !errors.As(err, &pe) || pe.Message() != want.fault || pe.Function != first.fn || pe.Position.String() != first.pos {
				t.Fatalf("without observer: %v, want %v", err, want)
			}
		}
	}
}
