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
type Alias = Outer
func Run() int {
    a, b := Outer{2}, Outer{7}
    f := Alias.Read
    first, second := a.Read, b.Read
    var r interface{ Read() int } = b
    return Outer.Read(a)+Outer.Read(b)+f(a)+r.Read()+
        (*Outer).Read(&a)+(*Alias).Read(&b)+first()+second()
}`
	for _, p := range programVariants(t, src) {
		code := engine.CodeOf(p)
		count := 0
		for _, fn := range code.Funcs {
			if fn.Name == "<Read>" {
				count++
				if pos := code.Files.Position(fn.Entry); pos.Line != 3 {
					t.Errorf("adapter entry = %v, want method declaration on line 3", pos)
				}
			}
		}
		if count != 2 {
			t.Errorf("compiled %d receiver adapters, want one each for Outer and *Outer", count)
		}
		if got, err := bindProgram(t, p)("Run").Call(); err != nil || got.Int() != 36 {
			t.Fatalf("Run = %v, %v", got, err)
		}
	}
}
