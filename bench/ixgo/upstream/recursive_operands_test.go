//go:build instruction

package upstream

import (
	"fmt"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Only observe calls across the host boundary. The reference tests also
// inspect private cache and dispatch internals, which are not compared.
type recursiveFixture struct {
	test      string
	source    ixgo.Mode
	bothPools bool
	check     func(instructionPair)
}

func TestReplayLoadedRecursiveOperands(t *testing.T) {
	report := scanCorpus(t)
	const dispatch = ixgo.EnableBytecodeDispatch
	direct := func(n, want, times int) func(instructionPair) {
		return func(p instructionPair) { p.repeatOperand("Run", times)(want, x.Int(n)) }
	}
	for _, tc := range []recursiveFixture{
		{"TestBytecodeChildCacheDepth", dispatch, false, func(p instructionPair) {
			run := p.repeatOperand("Run", 1)
			for _, n := range []int{300, 2, 400} {
				run(n+1, x.Int(n))
			}
		}},
		{"TestBytecodeRecursiveReturnOperands", ixgo.EnableInstructionExecution, false, checkRecursiveReturns},
		{"TestBytecodeMemoLinearRecursion", 0, false, direct(200, 20100, 1)},
		{"TestBytecodeMemoPlugin", dispatch | ixgo.EnableInstructionExecution, true, direct(20, 6765, 3)},
		{"TestBytecodeMemoEntryLeaf", dispatch, true, direct(10, 55, 3)},
		{"TestNumericRejectedCallLayout", dispatch, false, direct(40, 43, 5)},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := instructionSource(t, report, tc.test)
			tc.compare(t, src, false)
			tc.compare(t, src, true)
		})
	}
}

func (tc recursiveFixture) compare(t *testing.T, src string, memo bool) {
	t.Helper()
	opt := compiler.Options{Memoize: memo}
	p, err := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := cachedProgram(t, p)
	var flags ixgo.Mode
	if !memo {
		flags = ixgo.DisableMemo
	}
	wire, _ := exportSource(t, "main.go", src, ixgo.EnableBytecodeDispatch|flags)
	pools := []int{0}
	if tc.bothPools {
		pools = append(pools, 100000)
	}
	for _, pool := range pools {
		context := func(mode ixgo.Mode) *ixgo.Context {
			ctx := ixgo.NewContext(mode | flags)
			ctx.SetLeastCallForEnablePool(pool)
			return ctx
		}
		for _, budget := range []int{limit, 1} {
			t.Run(fmt.Sprintf("memo=%t/pool=%d/budget=%d", memo, pool, budget), func(t *testing.T) {
				ref := loadContext(t, context(tc.source), src)
				tc.check(instructionPair{t, ref, matrixInstance(t, p), budget})
				tc.check(linkedPair(t, wire, context(ixgo.EnableBytecodeDispatch), true, q, budget))
			})
		}
	}
}

// Rebind only between trials, never between depths or sibling calls.
func (p instructionPair) repeatOperand(name string, times int) func(any, ...x.Value) {
	f, err := p.vm.Bind(name)
	if err != nil {
		p.t.Fatal(err)
	}
	return func(want any, args ...x.Value) {
		p.t.Helper()
		input := make([]any, len(args))
		for j, v := range args {
			input[j] = v.Interface()
		}
		for range times {
			ref := p.run(name, input...)
			v, err := invoke(f, p.budget, args...)
			if err != nil || ref != want || v.Interface() != want {
				p.t.Fatalf("%s%v ixgo=%v ixgo2=%v err=%v want=%v", name, input, ref, v, err, want)
			}
		}
	}
}

func checkRecursiveReturns(p instructionPair) {
	t := p.t
	run := p.repeatOperand("Run", 5)
	f, err := p.vm.Bind("Pair")
	if err != nil {
		t.Fatal(err)
	}
	cases := [...]struct{ n, a, b int }{{0, 2, 3}, {7, 17, 2}, {8, 2, 19}}
	var held [len(cases)]retainedTuple
	for j, tc := range cases {
		run(tc.a*100+tc.b, x.Int(tc.n))
		r := p.run("Pair", tc.n).(ixgo.Tuple)
		v, err := invoke(f, p.budget, x.Int(tc.n))
		if err != nil {
			t.Fatal(err)
		}
		held[j] = retainedTuple{r, v.Results()}
	}
	p.repeatOperand("Wide", 5)(complex128(-15+4i), x.Int(5), x.Complex128(2-3i))
	p.repeatOperand("Fibonacci", 5)(144, x.Int(12))
	// Direct results must outlive all subsequent calls on the same binding.
	for j, tc := range cases {
		held[j].check(t, "Pair", tc.a, tc.b)
	}
}
