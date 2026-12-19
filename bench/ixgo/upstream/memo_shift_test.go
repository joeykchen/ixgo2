//go:build recursion

package upstream

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

type receiverTree struct {
	name, src string
	args      []x.Value
}

func treeFixture(t testing.TB, name string, args ...x.Value) receiverTree {
	t.Helper()
	src := scriptsFor(scanCorpus(t), "interp_memo_test.go", "TestInterpreterReceiver"+name, "main")
	if len(src) != 1 {
		t.Fatalf("%s: found %d fixtures", name, len(src))
	}
	return receiverTree{name, src[0], args}
}

func eachReceiverWidth(t testing.TB, name string, want int, visit func(base, src string)) {
	t.Helper()
	widths := 0
	for _, s := range scanCorpus(t).Scripts {
		if s.Test != "TestInterpreterReceiver"+name {
			continue
		}
		for _, r := range s.Receivers {
			visit(r.Base, r.Source)
			widths++
		}
	}
	if widths != want {
		t.Fatalf("%s: expected %d receiver widths, got %d", name, want, widths)
	}
}

func shiftTrees(t testing.TB) []receiverTree {
	t.Helper()
	var int8Src string
	eachReceiverWidth(t, "ShiftNegation", 11, func(base, src string) {
		if base == "int8" {
			int8Src = src
		}
	})
	if int8Src == "" {
		t.Fatal("missing int8 shift receiver")
	}
	n := x.Int(12)
	return []receiverTree{
		treeFixture(t, "NegativeShift", n, x.Int64(2)),
		treeFixture(t, "ExecutedShiftCounts", n, x.Int8(-127), x.Int16(7), x.Int16(7)),
		treeFixture(t, "BitwiseSeparateGraphs", n, x.Int8(-128), x.Uint64(7)),
		{"ShiftNegation", int8Src, []x.Value{n, x.Uint64(7), x.Uint64(2), x.Int(-3)}},
	}
}

// Reference-defined integer types are distinct in each interpreter. The
// full input table below also checks named identities with a type factory.
func (tc receiverTree) prepare(t testing.TB, memo bool, budget int) (*ixgo.Interp, []stateEntry) {
	t.Helper()
	ref := loadStateReference(t, tc.src, memo)
	result, err := ref.RunFunc("run", nativeArgs(tc.args)...)
	if err != nil {
		t.Fatal(err)
	}
	want, ok := result.(ixgo.Tuple)
	if !ok {
		want = ixgo.Tuple{result}
	}
	calls := receiverStateCalls(t, tc.src, memo)
	entries := []stateEntry{{"ixgo2", calls[0]}, {"loaded", calls[1]}}
	for _, entry := range entries {
		entry.fn.Budget = budget
		v, e := entry.fn.Call(tc.args...)
		if e != nil {
			t.Fatal(entry.name, e)
		}
		got := v.Results()
		if len(got) != len(want) {
			t.Fatal(entry.name, len(got), len(want))
		}
		for i, value := range got {
			a, b := reflect.ValueOf(value.Interface()), reflect.ValueOf(want[i])
			if a.Kind() != b.Kind() || a.Interface() != b.Convert(a.Type()).Interface() {
				t.Fatal(entry.name, i, a, b)
			}
		}
	}
	return ref, entries
}

func TestReplayShiftTree(t *testing.T) {
	for _, tc := range shiftTrees(t) {
		t.Run(tc.name, func(t *testing.T) {
			ref, entries := tc.prepare(t, true, 10000)
			switch tc.name {
			case "NegativeShift":
				for _, k := range []int64{-1, -256, math.MinInt64} {
					for range 2 {
						if _, err := ref.RunFunc("run", 4, k); err == nil || !strings.Contains(err.Error(), "negative shift") {
							t.Fatal("ixgo", k, err)
						}
						for _, entry := range entries {
							if _, err := entry.fn.Call(x.Int(4), x.Int64(k)); err == nil || !strings.Contains(err.Error(), "negative shift") {
								t.Fatal(entry.name, k, err)
							}
						}
					}
				}
			case "ExecutedShiftCounts":
				for _, loaded := range []bool{false, true} {
					check := receiverComparison(t, tc.src, "int16", "Count", ref, true, loaded)
					checkShiftCounts(12, check)
				}
			}
		})
	}
	eachReceiverWidth(t, "ShiftNegation", 11, func(base, src string) {
		t.Run(base, func(t *testing.T) {
			ref := loadStateReference(t, src, true)
			for _, loaded := range []bool{false, true} {
				check := receiverComparison(t, src, base, "Number", ref, true, loaded)
				checkShiftNegation(check)
			}
		})
	})
}

func BenchmarkReplayShiftTree(b *testing.B) {
	for _, tc := range shiftTrees(b) {
		tc.benchmark(b)
	}
}

func (tc receiverTree) benchmark(b *testing.B) {
	for _, memo := range []bool{false, true} {
		b.Run(fmt.Sprintf("%s/memo_%t", tc.name, memo), func(b *testing.B) {
			ref, entries := tc.prepare(b, memo, callLimit)
			measureState(b, "run", ref, entries, func() []x.Value { return tc.args })
		})
	}
}
