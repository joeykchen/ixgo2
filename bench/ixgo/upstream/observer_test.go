package upstream

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type observedFault struct {
	pos, fn, reason string
	unhandled       bool
}

type instructionInput struct {
	entry  string
	arg    any
	input  ixgo2.Value
	result any // nil denotes an unhandled panic
}

func TestReplayInstructionHooks(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		test, file string
		replace    bool
		inputs     []instructionInput
	}{
		{"TestPR598SliceAssertPanicIdentity", "pr598_slice_assert.go", true, []instructionInput{
			{"Slice", 4, ixgo2.Int(4), nil},
			{"Slice3", 4, ixgo2.Int(4), nil},
			{"Assert", "bad", ixgo2.Any("bad"), nil},
			{"Assert", nil, ixgo2.Any(nil), nil},
			{"CommaOK", "bad", ixgo2.Any("bad"), false},
			{"CommaOK", nil, ixgo2.Any(nil), false},
		}},
		{"TestInstructionCallbacksWithoutSSASourceTable", "native_source.go", false, []instructionInput{
			{"Run", 1, ixgo2.Int(1), []int{1}},
			{"Run", 3, ixgo2.Int(3), nil},
		}},
		{"TestInstructionUnaryDerefWithoutSSASourceTable", "unary_native_source.go", false, []instructionInput{
			{"Run", (*int)(nil), ixgo2.Pointer[int](nil), nil},
		}},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := instructionSource(t, report, tc.test)
			p, err := compiler.Compile(tc.file, src, nil)
			if err != nil {
				t.Fatal(err)
			}
			var replacement error
			if tc.replace {
				replacement = errors.New("replacement panic")
			}
			for _, mode := range []ixgo.Mode{0, ixgo.EnableInstructionExecution} {
				compareHooks(t, tc.file, src, p, mode, replacement, tc.inputs)
			}
		})
	}
}

// Compare public source coordinates, function, payload and propagation
// order. PCs and debug instruction counts depend on the bytecode format.
func compareHooks(t *testing.T, file, src string, p *ixgo2.Program, mode ixgo.Mode, replacement error, inputs []instructionInput) {
	var want, got []observedFault
	var refDebug, vmDebug bool
	ctx := ixgo.NewContext(ixgo.DisableMemo | mode)
	ctx.SetDebug(func(info *ixgo.DebugInfo) { refDebug = refDebug || info.Position().Filename == file })
	ctx.SetPanic(func(info *ixgo.PanicInfo) {
		_, fatal := info.Error.(ixgo.FatalError)
		want = append(want, observedFault{info.Position().String(), info.Parent().Name(), fmt.Sprint(info.Error), fatal})
		if replacement != nil && !fatal {
			info.Error = replacement
		}
	})
	ref, e := ctx.LoadInterp(file, src)
	if e != nil {
		t.Fatal(e)
	}
	defer ref.UnsafeRelease()
	for _, budget := range []int{limit, 1} {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		i.SetDebug(func(info ixgo2.DebugInfo) { vmDebug = vmDebug || info.Position.Filename == file })
		i.SetPanic(func(info *ixgo2.PanicInfo) {
			if info.CommaOK != (info.Function == "CommaOK") {
				t.Fatal(*info)
			}
			got = append(got, observedFault{info.Position.String(), info.Function, info.Message(), info.Unhandled})
			if replacement != nil && !info.Unhandled {
				info.Value = replacement
			}
		})
		for _, in := range inputs {
			want, got = nil, nil
			refDebug, vmDebug = false, false
			a, ea := ref.RunFunc(in.entry, in.arg)
			b, eb := instructionCall(t, i, budget, in.entry, in.input)
			if !slices.Equal(want, got) || !refDebug || !vmDebug {
				t.Fatalf("%s(%v) debug=%v/%v, ixgo=%v ixgo2=%v", in.entry, in.arg, refDebug, vmDebug, want, got)
			}
			if in.result == nil {
				var pe *ixgo2.PanicError
				if len(got) != 2 || got[0].unhandled || !got[1].unhandled || ea == nil || !errors.As(eb, &pe) || ea.Error() != pe.Message() {
					t.Fatalf("%s(%v) events=%v, ixgo=%v ixgo2=%v", in.entry, in.arg, got, ea, eb)
				}
				if replacement != nil && pe.Value != replacement {
					t.Fatalf("replacement lost: %v", pe)
				}
				continue
			}
			if ea != nil || eb != nil || !reflect.DeepEqual(in.result, a) || !reflect.DeepEqual(in.result, b.Interface()) {
				t.Fatalf("%s(%v) ixgo=%v/%v ixgo2=%v/%v", in.entry, in.arg, a, ea, b.Interface(), eb)
			}
			if in.entry == "CommaOK" && len(got) != 1 || in.entry == "Run" && len(got) != 0 {
				t.Fatalf("unexpected events %v", got)
			}
		}
	}
}
