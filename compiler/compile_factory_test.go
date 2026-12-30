package compiler

import (
	"go/token"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestNewCodeInitializesCoreTables(t *testing.T) {
	fs := token.NewFileSet()
	p := newCode(fs, "linux/arm64", engine.LoadOptions{}, false)
	if p.Files != fs || p.Target != "linux/arm64" || p.Symbols != nil {
		t.Fatalf("newCode core fields = %#v", p)
	}
	if p.Globals == nil || p.Names == nil {
		t.Fatal("newCode omitted core symbol tables")
	}
}

func TestNewCodeInitializesExposedSymbols(t *testing.T) {
	s := newCode(token.NewFileSet(), "js/wasm", engine.LoadOptions{}, true).Symbols
	if s == nil || s.Methods == nil || s.Declarations == nil || s.Constants == nil ||
		s.Types == nil || s.Aliases == nil {
		t.Fatal("newCode omitted exposed symbol tables")
	}
	s.Aliases["x"] = "y"
	other := newCode(token.NewFileSet(), "js/wasm", engine.LoadOptions{}, true).Symbols
	if _, ok := other.Aliases["x"]; ok {
		t.Fatal("newCode reused the alias table")
	}
}
