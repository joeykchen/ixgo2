package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
)

const mixedArgumentCalls = `package main
 func add(s string, n int) int {return len(s)+n}
 func mul(text string, value int) int {return len(text)*value}
 func reverse(n int, s string) int {return n-len(s)}
 func run(n int) int {
  n=add("ab",n)
  n=mul("abc",n)
  return reverse(n,"x")
 }
 func nested(n int)int {return mul("abc",add("x",n))}
`

func TestSharedScalarArgumentWindows(t *testing.T) {
	for _, p := range programVariants(t, mixedArgumentCalls) {
		bind := bindProgram(t, p)
		for _, tc := range []struct {
			name string
			want int
		}{{"run", 17}, {"nested", 15}} {
			f := bind(tc.name)
			var bases []engine.Reg
			for _, in := range engine.State(f).Entry.Code {
				if in.Op == engine.OpCall {
					bases = append(bases, in.B)
				}
			}
			if tc.name == "run" && (len(bases) != 3 || bases[0] != bases[1] || bases[0] == bases[2]) {
				t.Fatalf("unexpected sibling windows: %v", bases)
			}
			if tc.name == "nested" && (len(bases) != 2 || bases[0] == bases[1]) {
				t.Fatalf("overlapping nested windows: %v", bases)
			}
			for _, budget := range []int{1, engine.DefaultBudget} {
				if v, _, err := frames.Invoke(f, budget, engine.Int(4)); err != nil || v.Int() != tc.want {
					t.Fatal(tc.name, budget, v, err)
				}
			}
		}
	}
}

func BenchmarkBindMixedArguments(b *testing.B) {
	i, _ := blockInstance(b, mixedArgumentCalls+"func Frame(n int) int { n=add(\"a\",n); return mul(\"b\",n) }")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := i.Bind("Frame"); err != nil {
			b.Fatal(err)
		}
	}
}
