package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestMethodAdapterReuse(t *testing.T) {
	const src = `package main
type Base int
func (n Base) Read() int { return int(n) }
type Outer struct{ Base }
func Run() int {
    a, b := Outer{2}, Outer{7}
    f := Outer.Read
    var r interface{ Read() int } = b
    return Outer.Read(a)+Outer.Read(b)+f(a)+r.Read()
}`
	for _, p := range programVariants(t, src) {
		count := 0
		for _, fn := range engine.CodeOf(p).Funcs {
			if fn.Name == "<Read>" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("compiled %d receiver adapters, want 1", count)
		}
		if got, err := bindProgram(t, p)("Run").Call(); err != nil || got.Int() != 18 {
			t.Fatalf("Run = %v, %v", got, err)
		}
	}
}
