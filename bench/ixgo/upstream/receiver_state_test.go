package upstream

import (
	"fmt"
	"go/ast"
	"math"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Evaluate the original alias/definition switch and both ReplaceAll calls.
// The unexpanded DECL placeholder is not a Go declaration.
func receiverStateSource(t testing.TB) func(...any) string {
	t.Helper()
	body := fixtureBlock(t, "interp_memo_test.go", "TestInterpreterReceiverFloatingFullState")
	loop := body.List[0].(*ast.RangeStmt).Body.List[0].(*ast.RangeStmt).Body.List
	run := loop[3].(*ast.ExprStmt).X.(*ast.CallExpr)
	block := run.Args[1].(*ast.FuncLit).Body.List
	return generateString(t, append(loop[:3:3], block[:2]...), "base string, defined bool", "fmt.Sprint(src)")
}

func receiverStateCalls(t testing.TB, src string, memo bool) [2]*x.Func {
	t.Helper()
	p, err := (compiler.Options{Memoize: memo}).CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var calls [2]*x.Func
	for j, program := range []*x.Program{p, cachedProgram(t, p)} {
		i, err := program.New()
		if err != nil {
			t.Fatal(err)
		}
		calls[j], err = i.Bind("run")
		if err != nil {
			t.Fatal(err)
		}
	}
	return calls
}

func TestReplayReceiverState(t *testing.T) {
	source := receiverStateSource(t)
	for _, defined := range []bool{false, true} {
		t.Run(fmt.Sprintf("float32/defined=%t", defined), func(t *testing.T) {
			checkReceiverState(t, source("float32", defined), []uint32{0, 1, 1 << 31, 0x7f800000, 0xff800000, 0x7fc00123, 0xffc00456, 0x7f800123}, math.Float32frombits, math.Float32bits, x.Float32)
		})
		t.Run(fmt.Sprintf("float64/defined=%t", defined), func(t *testing.T) {
			checkReceiverState(t, source("float64", defined), []uint64{0, 1, 1 << 63, 0x7ff0000000000000, 0xfff0000000000000, 0x7ff8000000000123, 0xfff8000000000456, 0x7ff0000000000123}, math.Float64frombits, math.Float64bits, x.Float)
		})
	}
}

func checkReceiverState[T float32 | float64, W uint32 | uint64](t *testing.T, src string, bits []W, from func(W) T, word func(T) W, arg func(T) x.Value) {
	t.Helper()
	ref := loadReference(t, src)
	plain, memo := receiverStateCalls(t, src, false), receiverStateCalls(t, src, true)
	for j, a := range bits {
		b := bits[(j+1)%len(bits)]
		want := [3]W{a, b, a}
		// The reference permits float32 conversion to quiet signaling NaNs.
		if _, single := any(a).(uint32); single {
			for i, v := range want {
				if v&0x7f800000 == 0x7f800000 && v&0x007fffff != 0 {
					want[i] |= 0x00400000
				}
			}
		}
		check := func(v []any) {
			t.Helper()
			if len(v) != 3 {
				t.Fatalf("expected three results, got %v", v)
			}
			got := [3]W{word(v[0].(T)), word(v[1].(T)), word(v[2].(T))}
			if got != want {
				t.Fatalf("state %x, want %x", got, want)
			}
		}
		left, right := from(a), from(b)
		value, err := ref.RunFunc("run", 4, left, right)
		if err != nil {
			t.Fatal(err)
		}
		check(value.(ixgo.Tuple))
		for _, f := range []*x.Func{plain[0], plain[1], memo[0], memo[1]} {
			for _, budget := range []int{limit, 1} {
				result, err := invoke(f, budget, x.Int(4), arg(left), arg(right))
				if err != nil {
					t.Fatal(err)
				}
				check(result.Interface().([]any))
			}
		}
		// At depth 12 the uncached function visits over half a million leaves.
		// Enforce the budget on a single call without automatic resumes.
		for _, f := range memo {
			f.Budget = 10_000
			result, err := f.Call(x.Int(12), arg(left), arg(right))
			if err != nil {
				t.Fatal(err)
			}
			check(result.Interface().([]any))
		}
	}
}
