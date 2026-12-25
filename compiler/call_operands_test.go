package compiler

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestCallOperandOrder(t *testing.T) {
	const src = `package main
var n int
func next() int { n++; return n }
func pair() (int, int) { return next(), next() }
func parts() (float64, float64) { return float64(next()), float64(next()) }
func Run() int {
	defer join(pair())
	a := join(next(), next())
	b := join(pair())
	z := complex(parts())
	return a + b + int(real(z))*10 + int(imag(z))
}`
	var seen []int
	p, q := hostPrograms(t, "operands.go", src, engine.Bindings{
		"join": func(x, y any) int {
			v := x.(int)*10 + y.(int)
			seen = append(seen, v)
			return v
		},
	})
	for _, prog := range []*engine.Program{p, q} {
		seen = nil
		got, err := bindProgram(t, prog)("Run").Call()
		if err != nil || got.Int() != 34+56+78 || !slices.Equal(seen, []int{34, 56, 12}) {
			t.Fatalf("Run = %v, %v, calls = %v", got, err, seen)
		}
	}
}
