package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
)

const mixedArgumentCalls = `package main
	func add(s string, n int) int { return len(s)+n }
	func mul(text string, value int) int { return len(text)*value }
	func reverse(n int, s string) int { return n-len(s) }
	func boxed(s any, n int) int { return len(s.(string))+n }
	type Label string
	func join(label Label, n int) int { return 10*n+len(label) }
	func Frame(n int) int {
		n = add("ab", n)
		n = mul("abc", n)
		n = reverse(n, "x")
		n = boxed("ab", n)
		return join("abc", add("x", n))
	}`

func TestSharedScalarArgumentWindows(t *testing.T) {
	for _, p := range programVariants(t, mixedArgumentCalls) {
		f := bindProgram(t, p)("Frame")
		var bases []engine.Reg
		for _, in := range engine.State(f).Entry.Code {
			if in.Op == engine.OpCall {
				bases = append(bases, in.B)
			}
		}
		if len(bases) != 6 || bases[0] != bases[1] || bases[0] == bases[2] || bases[0] == bases[3] {
			t.Fatalf("unexpected sibling windows: %v", bases)
		}
		if bases[4] == bases[5] {
			t.Fatal("nested call reused a live argument window")
		}
		for _, budget := range []int{1, engine.DefaultBudget} {
			if v, _, err := frames.Invoke(f, budget, engine.Int(4)); err != nil || v.Int() != 203 {
				t.Fatal(budget, v, err)
			}
		}
	}
}

func BenchmarkBindMixedArguments(b *testing.B) {
	i, f := blockInstance(b, mixedArgumentCalls)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := i.Bind("Frame"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(engine.State(f).Entry.Size), "slots")
}
