package compiler

import (
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
)

// Link discards unused keys. Check the emitted code before it gets there.
func TestMemoReceiverEmission(t *testing.T) {
	const src = `package main
type Box[T any] struct{ Value T }
func (b Box[T]) Get() T { return b.Value }
type Plain struct{ Value int }
func (b Plain) Get() int { return b.Value }
func Read() int { return Box[int]{3}.Get() + Plain{4}.Get() }`
	for _, enabled := range []bool{false, true} {
		p := &engine.Code{Files: token.NewFileSet(), Names: map[string]engine.Reg{}}
		files, err := gofront.ParseFiles(p.Files, "", map[string]string{"input.go": src})
		if err != nil {
			t.Fatal(err)
		}
		c := compilation{p: p, memoize: enabled, funcs: map[types.Object]engine.Reg{}}
		if err := c.compileUnit(nil, types.NewPackage(scriptPath, "main"), files, unitBindings{}); err != nil {
			t.Fatal(err)
		}
		c.compileInstances()
		want := 0
		if enabled && engine.MemoEnabled {
			want = 2
		}
		if len(p.MemoFields) != want {
			t.Errorf("memoize=%v: got keys %v, want %d", enabled, p.MemoFields, want)
		}
	}
}
