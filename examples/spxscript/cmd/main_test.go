package main

import (
	"os"
	"path/filepath"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestSPX(t *testing.T) {
	name := "../../flight.spx"
	if err := run([]string{"-frames", "3", name}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-event", "onClick", name}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-event", "onUnknown", name}); err == nil {
		t.Fatal("expected missing handler error")
	}
}

func TestKeyAndBudget(t *testing.T) {
	name := filepath.Join(t.TempDir(), "actor.spx")
	if err := os.WriteFile(name, []byte(`onKey KeyUp, => { for {} }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-event", "onKey", "-key", "KeyUp", "-budget", "8", name}); err != ixgo2.ErrBudget {
		t.Fatal(err)
	}
	if err := run([]string{"-frames", "0", name}); err == nil {
		t.Fatal("zero frames accepted")
	}
}
