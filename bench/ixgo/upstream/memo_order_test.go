//go:build recursion

package upstream

import (
	"fmt"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Use the original method body. Two independent receiver fields are reset
// to the same input before each child, but their rounded outputs differ.
func orderedReceiver(t testing.TB, base string) string {
	t.Helper()
	for _, script := range scanCorpus(t).Scripts {
		if script.Test == "TestInterpreterReceiverFloatingArithmeticOrder" {
			for _, r := range script.Receivers {
				if r.Base == base {
					return r.Source
				}
			}
		}
	}
	t.Fatalf("missing ordered floating receiver for %s", base)
	return ""
}

func orderedArgs(base string) []x.Value {
	if base == "float32" {
		return []x.Value{x.Int(12), x.Float32(1), x.Float32(1 << 54)}
	}
	return []x.Value{x.Int(12), x.Float(1), x.Float(1 << 54)}
}

func TestReplayMemoReceiverOrder(t *testing.T) {
	for _, base := range []string{"float32", "float64"} {
		t.Run(base, func(t *testing.T) {
			src := orderedReceiver(t, base)
			args := orderedArgs(base)
			ref := loadStateReference(t, src, false)
			want, err := ref.RunFunc("run", nativeArgs(args)...)
			if err != nil {
				t.Fatal(err)
			}
			expected := want.(ixgo.Tuple)
			for _, f := range receiverStateCalls(t, src, true) {
				f.Budget = 10_000
				v, err := f.Call(args...)
				if err != nil {
					t.Fatalf("ordered floating receiver exceeded %d instructions: %v", f.Budget, err)
				}
				got := v.Results()
				if len(got) != len(expected) {
					t.Fatal(got, expected)
				}
				for j, g := range got {
					if !sameReceiverValue(g.Interface(), expected[j], base, "", nil) {
						t.Fatal(j, g.Interface(), expected[j])
					}
				}
			}
		})
	}
}

func BenchmarkReplayReceiverOrder(b *testing.B) {
	for _, base := range []string{"float32", "float64"} {
		src := orderedReceiver(b, base)
		for _, memo := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/memo_%t", base, memo), func(b *testing.B) {
				ref := loadStateReference(b, src, memo)
				calls := receiverStateCalls(b, src, memo)
				measureState(b, "run", ref, []stateEntry{{"ixgo2", calls[0]}, {"loaded", calls[1]}}, func() []x.Value { return orderedArgs(base) })
			})
		}
	}
}
