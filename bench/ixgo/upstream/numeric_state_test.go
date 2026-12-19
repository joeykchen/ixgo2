//go:build recursion

package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"math"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

type stateCase struct {
	kind, op, src           string
	depth, operand, initial int
	fault                   string
}

// Extract the actual loop domains and fmt.Sprintf templates. Only the
// original statements constructing the operator list run in the reference.
func numericStateCases(t testing.TB, test string) []stateCase {
	t.Helper()
	outer := fixtureBlock(t, "interp_memo_test.go", test).List[0].(*ast.RangeStmt)
	var pattern string
	for n := range ast.Preorder(outer.Body) {
		if call, ok := n.(*ast.CallExpr); ok && types.ExprString(call.Fun) == "fmt.Sprintf" {
			pattern = fixtureString(t, call.Args[0])
			break
		}
	}
	if pattern == "" {
		t.Fatal("missing script template", test)
	}
	var operations func(...any) string
	if test == "TestInterpreterNumericState" {
		operations = generateString(t, outer.Body.List[:2], "kind string", `strings.Join(operations,fmt.Sprintln())`)
	}
	var cases []stateCase
	for _, expr := range outer.X.(*ast.CompositeLit).Elts {
		k := fixtureString(t, expr)
		switch test {
		case "TestInterpreterStatePanic":
			operand, fault := 0, "divide by zero"
			if k == "*p <<= x" {
				operand, fault = -1, "negative shift"
			}
			cases = append(cases, stateCase{"int", k, fmt.Sprintf(pattern, k), 0, operand, 7, fault})
		case "TestInterpreterNumericState":
			for op := range strings.SplitSeq(operations(k), "\n") {
				cases = append(cases, stateCase{k, op, fmt.Sprintf(pattern, k, op), 8, 3, 3, ""})
			}
		case "BenchmarkInterpreterState":
			cases = append(cases, stateCase{k, "mul", fmt.Sprintf(pattern, k), 16, 3, 0, ""})
		}
	}
	return cases
}

func (tc stateCase) args() []x.Value {
	n, arg, init := x.Int(tc.depth), tc.operand, tc.initial
	switch tc.kind {
	case "int64":
		return []x.Value{n, x.Int64(int64(arg)), x.Pointer(new(int64(init)))}
	case "float64":
		return []x.Value{n, x.Float(float64(arg)), x.Pointer(new(float64(init)))}
	case "float32":
		return []x.Value{n, x.Float32(float32(arg)), x.Pointer(new(float32(init)))}
	case "int":
		return []x.Value{x.Int(arg), x.Pointer(new(init))}
	}
	panic(tc.kind)
}

func stateBits(args []x.Value) uint64 {
	switch v := args[len(args)-1].Interface().(type) {
	case *int:
		return uint64(*v)
	case *int64:
		return uint64(*v)
	case *float64:
		return math.Float64bits(*v)
	case *float32:
		return uint64(math.Float32bits(*v))
	}
	panic("unexpected state pointer")
}

func loadStateReference(t testing.TB, src string, memo bool) *ixgo.Interp {
	t.Helper()
	mode := ixgo.DisableMemo
	if memo {
		mode = 0
	}
	return loadContext(t, ixgo.NewContext(mode), src)
}

type stateEntry struct {
	name string
	fn   *x.Func
}

func (tc stateCase) prepare(t testing.TB, memo bool) (*ixgo.Interp, []stateEntry) {
	t.Helper()
	ref := loadStateReference(t, tc.src, memo)
	p, err := (compiler.Options{Memoize: memo}).CompileFiles(map[string]string{"main.go": tc.src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ref, []stateEntry{
		{"ixgo2", bindRecursion(t, p, "f", callLimit)},
		{"loaded", bindRecursion(t, cachedProgram(t, p), "f", callLimit)},
	}
}

func (tc stateCase) check(t *testing.T) {
	t.Helper()
	// A failed write leaves the destination unchanged. For a successful
	// write the unoptimized reference supplies the exact bits.
	want := uint64(tc.initial)
	repeats := 1
	if tc.fault != "" {
		repeats = 2
	}
	for _, memo := range []bool{false, true} {
		ref, entries := tc.prepare(t, memo)
		check := func(path string, args []x.Value, err error) {
			t.Helper()
			if (err != nil) != (tc.fault != "") || err != nil && !strings.Contains(err.Error(), tc.fault) {
				t.Fatalf("%s memo=%v: expected %q got %v", path, memo, tc.fault, err)
			}
			if got := stateBits(args); got != want {
				t.Fatalf("%s memo=%v bits %#x, want %#x", path, memo, got, want)
			}
		}
		for range repeats {
			args := tc.args()
			_, err := ref.RunFunc("f", nativeArgs(args)...)
			if !memo && tc.fault == "" {
				want = stateBits(args)
			}
			check("ixgo", args, err)
			for _, budget := range []int{callLimit, 1} {
				for _, entry := range entries {
					args := tc.args()
					_, err := invoke(entry.fn, budget, args...)
					check(fmt.Sprintf("%s budget=%d", entry.name, budget), args, err)
				}
			}
		}
	}
}

func TestReplayNumericState(t *testing.T) {
	for _, group := range []struct {
		name  string
		count int
	}{
		{"TestInterpreterNumericState", 22}, {"TestInterpreterStatePanic", 3}, {"BenchmarkInterpreterState", 2},
	} {
		cases := numericStateCases(t, group.name)
		if len(cases) != group.count {
			t.Fatal(group.name, len(cases))
		}
		for _, tc := range cases {
			t.Run(tc.kind+"/"+tc.op, tc.check)
		}
	}
}

// Both the scalar and receiver benchmarks exercise the same three
// entry points with a warmed call stack and fresh per-call memoization.
func measureState(b *testing.B, name string, ref *ixgo.Interp, entries []stateEntry, args func() []x.Value) {
	measure := func(path string, call func() error) {
		b.Run(path, func(b *testing.B) {
			if err := call(); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := call(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	input := nativeArgs(args())
	measure("ixgo", func() error { _, err := ref.RunFunc(name, input...); return err })
	for _, entry := range entries {
		input := args()
		measure(entry.name, func() error { _, err := entry.fn.Call(input...); return err })
	}
}

func BenchmarkReplayNumericState(b *testing.B) {
	for _, tc := range numericStateCases(b, "BenchmarkInterpreterState") {
		for _, memo := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/memo_%v", tc.kind, memo), func(b *testing.B) {
				ref, entries := tc.prepare(b, memo)
				measureState(b, "f", ref, entries, tc.args)
			})
		}
	}
}

func BenchmarkReplayReceiverState(b *testing.B) {
	src := receiverStateSource(b)("float64", true)
	for _, memo := range []bool{false, true} {
		b.Run(fmt.Sprintf("float64/memo_%v", memo), func(b *testing.B) {
			ref := loadStateReference(b, src, memo)
			calls := receiverStateCalls(b, src, memo)
			measureState(b, "run", ref, []stateEntry{{"ixgo2", calls[0]}, {"loaded", calls[1]}}, func() []x.Value { return []x.Value{x.Int(8), x.Float(0.5), x.Float(-9.25)} })
		})
	}
}
