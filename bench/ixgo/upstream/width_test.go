package upstream

import (
	"math"
	"os"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReceiverPointerAndShift(t *testing.T) {
	r := scanCorpus(t)
	lookup := func(t *testing.T, test, typ string) func(string, ...ixgo2.Value) {
		t.Helper()
		sources := scriptsFor(r, "interp_memo_test.go", "TestInterpreterReceiver"+test, "main")
		if len(sources) != 1 {
			t.Fatalf("%s: found %d inputs", test, len(sources))
		}
		return receiverCheck(t, sources[0], "int16", typ)
	}
	t.Run("Pointer", func(t *testing.T) {
		check := lookup(t, "AffinePointerOperand", "Number")
		for _, initial := range []int{0, 7, 32767} {
			for _, k := range []int{0, -3, 129} {
				check("run", ixgo2.Int(9), ixgo2.Int(initial), ixgo2.Int(k))
			}
		}
	})
	t.Run("Shift", func(t *testing.T) {
		check := lookup(t, "ExecutedShiftCounts", "Count")
		checkShiftCounts(5, check)
	})
}

func checkShiftCounts(depth int, check func(string, ...ixgo2.Value)) {
	for _, s := range []int16{0, 1, 7, 8, 63, 64, 255, 256} {
		check("run", ixgo2.Int(depth), ixgo2.Int8(-127), ixgo2.Int16(s), ixgo2.Int16(s))
	}
	check("run", ixgo2.Int(0), ixgo2.Int8(-127), ixgo2.Int16(-100), ixgo2.Int16(-100))
}

func TestReplayIntegerLoads(t *testing.T) {
	r := scanCorpus(t)
	check := func(t *testing.T, test string, fn func(instructionPair)) {
		src := scriptsFor(r, "unop_load_test.go", test, "main")
		if len(src) == 0 && os.Getenv("IXGO_SUITE") != "local" {
			t.Skip("integer load tests absent from upstream release")
		}
		if len(src) != 1 {
			t.Fatal(len(src))
		}
		compareWithReference(t, src[0], "", func(t *testing.T, src string) *ixgo.Interp {
			ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg)
			if test == "TestIntegerRegisterBoundaries" {
				ctx.SetLeastCallForEnablePool(0)
			}
			return loadContext(t, ctx, src)
		}, fn)
	}
	t.Run("Snapshot", func(t *testing.T) {
		check(t, "TestIntegerRegisterBoundaries", func(p instructionPair) {
			for _, n := range []int{-1, 0, 1, 255, 256, 4095, 4096, 100000, math.MaxInt} {
				start := n
				want := []any{n, n + 1, n - 1, n + 2, n - 2, 1 - n}
				ref := p.run("Snapshot", &n, 2)
				got := p.call("Snapshot", ixgo2.Pointer(&start), ixgo2.Int(2)).Interface()
				if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(ref, want) || start != n {
					t.Fatalf("input %d: %v %v %v", n, got, ref, want)
				}
			}
		})
	})
	t.Run("Sum", func(t *testing.T) {
		check(t, "BenchmarkIntegerLoop", func(p instructionPair) {
			for _, n := range []int{512, 65536} {
				b := n
				want := 1024*n + 1024*1023/2
				ref := p.run("Sum", &n)
				got := p.call("Sum", ixgo2.Pointer(&b)).Int()
				if got != want || ref != want || n != b {
					t.Fatalf("input %d: %v %v %v", n, got, ref, want)
				}
			}
		})
	})
}
