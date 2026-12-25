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
	p := newCode(token.NewFileSet(), "js/wasm", engine.LoadOptions{}, true)
	if p.Symbols == nil {
		t.Fatal("newCode omitted exposed symbols")
	}
	if p.Symbols.Methods == nil || p.Symbols.Declarations == nil || p.Symbols.Constants == nil ||
		p.Symbols.Types == nil || p.Symbols.Aliases == nil {
		t.Fatal("newCode omitted exposed symbol tables")
	}
}

func TestNewHostSymbolsAreIndependent(t *testing.T) {
	a, b := newHostSymbols(), newHostSymbols()
	a.Aliases["x"] = "y"
	if _, ok := b.Aliases["x"]; ok {
		t.Fatal("newHostSymbols reused the alias table")
	}
}
