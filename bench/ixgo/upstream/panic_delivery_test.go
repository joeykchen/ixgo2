package upstream

import (
	"errors"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type faultDelivery struct {
	fn, decl, pos, payload string
	unhandled              bool
}

type observedDelivery struct {
	events []faultDelivery
	value  any
	fault  string
}

func (out *observedDelivery) observeReference(ctx *ixgo.Context, replacement error) {
	ctx.SetPanic(func(info *ixgo.PanicInfo) {
		_, fatal := info.Error.(ixgo.FatalError)
		fn := info.Parent()
		out.events = append(out.events, faultDelivery{
			fn.Name(), info.FileSet().Position(fn.Pos()).String(),
			info.Position().String(), info.Error.Error(), fatal,
		})
		if replacement != nil && !fatal {
			info.Error = replacement
		}
	})
}

func (out *observedDelivery) observeInstance(i *ixgo2.Instance, replacement error) {
	i.SetPanic(func(info *ixgo2.PanicInfo) {
		out.events = append(out.events, faultDelivery{
			info.Function, info.Declaration.String(),
			info.Position.String(), info.Message(), info.Unhandled,
		})
		if replacement != nil && !info.Unhandled {
			info.Value = replacement
		}
	})
}

func referenceDelivery(t *testing.T, src, name string, mode ixgo.Mode, replacement error, args []any) observedDelivery {
	t.Helper()
	return observeReference(t, name, mode, replacement, args, func(ctx *ixgo.Context) (*ixgo.Interp, error) { return ctx.LoadInterp("probe.go", src) })
}

type diagnosticLoader func(*ixgo.Context) (*ixgo.Interp, error)

func observeReference(t *testing.T, name string, mode ixgo.Mode, replacement error, args []any, load diagnosticLoader) observedDelivery {
	t.Helper()
	var out observedDelivery
	ctx := ixgo.NewContext(ixgo.DisableMemo | mode)
	out.observeReference(ctx, replacement)
	r, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer r.UnsafeRelease()
	if err := r.RunInit(); err != nil {
		t.Fatal(err)
	}
	out.value, err = r.RunFunc(name, args...)
	if err != nil {
		out.fault = err.Error()
	}
	return out
}

func candidateDelivery(t *testing.T, p *ixgo2.Program, name string, budget int, replacement error, args []ixgo2.Value) observedDelivery {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return observeCandidate(t, i, name, budget, replacement, args)
}

func observeCandidate(t *testing.T, i *ixgo2.Instance, name string, budget int, replacement error, args []ixgo2.Value) observedDelivery {
	t.Helper()
	var out observedDelivery
	out.observeInstance(i, replacement)
	v, err := instructionCall(t, i, budget, name, args...)
	out.value = v.Interface()
	if err != nil {
		var pe *ixgo2.PanicError
		if !errors.As(err, &pe) {
			t.Fatal(err)
		}
		out.fault = pe.Message()
	}
	return out
}

func TestReplayPanicDelivery(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		path, test, name string
		args             []int
	}{
		{"bytecode_test.go", "TestBytecodeSharedContextPositions", "Run", nil},
		{"bytecode_test.go", "TestBytecodeLineDirective", "Run", nil},
		{"context_test.go", "TestPanicInfoFileSet", "Run", nil},
		{"context_test.go", "TestCallerFramesOnPanic", "main", nil},
		{"interp_test.go", "TestPanicError", "main", nil},
		{"interp_test.go", "TestPanicErrorRecover", "main", nil},
		{"instruction_test.go", "TestBytecodeDispatchPCSynchronization", "Recover", nil},
		{"instruction_test.go", "TestValueDescriptionExecution", "divide", []int{0}},
		{"instruction_test.go", "TestBytecodeDispatchLeafInlining", "Unsafe", []int{0}},
		{"instruction_test.go", "TestBinaryDescriptionRuntimeEdges", "zero", nil},
		{"instruction_test.go", "TestBinaryDescriptionRuntimeEdges", "negative", []int{-1}},
		{"instruction_test.go", "TestBinaryDescriptionRuntimeEdges", "ifacePanic", nil},
		{"instruction_test.go", "TestBytecodeNumericCalls", "Recover", nil},
		{"instruction_test.go", "TestBytecodeNumericLeafCalls", "RecoverShift", nil},
		{"instruction_test.go", "TestBytecodeNumericSlots", "Divide", []int{0}},
	} {
		t.Run(tc.test+"/"+tc.name, func(t *testing.T) {
			inputs := scriptsFor(report, tc.path, tc.test, "main")
			if len(inputs) != 1 {
				t.Fatal("missing source", tc.test, len(inputs))
			}
			src := inputs[0]
			p, e := compiler.Compile("probe.go", src, nil)
			if e != nil {
				t.Fatal(e)
			}
			var args []any
			var params []ixgo2.Value
			for _, n := range tc.args {
				args = append(args, n)
				params = append(params, ixgo2.Int(n))
			}
			for _, replacement := range []error{nil, errors.New("replacement")} {
				want := referenceDelivery(t, src, tc.name, 0, replacement, args)
				for _, mode := range []ixgo.Mode{ixgo.EnableInstructionExecution, ixgo.EnableBytecodeDispatch} {
					if got := referenceDelivery(t, src, tc.name, mode, replacement, args); !reflect.DeepEqual(want, got) {
						t.Fatalf("ixgo mode=%v: default=%v observed=%v", mode, want, got)
					}
				}
				for _, budget := range []int{limit, 1} {
					if got := candidateDelivery(t, p, tc.name, budget, replacement, params); !reflect.DeepEqual(want, got) {
						t.Fatalf("replace=%v budget=%d: ixgo=%v ixgo2=%v", replacement, budget, want, got)
					}
				}
			}
		})
	}
}
