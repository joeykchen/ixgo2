package main

import (
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestClassEventsAfterReload(t *testing.T) {
	var original, replay listeners
	p, err := original.compile()
	if err != nil {
		t.Fatal(err)
	}
	image, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	// Reload with only native bindings. No source package or XGo front end
	// is needed to reconstruct the script's classes and methods.
	q, err := (ixgo2.LoadOptions{}).LoadBytecode(image, replay.bindings())
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*ixgo2.Program{p, q} {
		if code, err := program.RunMain(); err != nil || code != 0 {
			t.Fatalf("RunMain: exit %d, %v", code, err)
		}
	}
	pulse := func(list listeners, key, score, total int) {
		t.Helper()
		if len(list) != 2 {
			t.Fatalf("registered %d listeners", len(list))
		}
		a, b := list[0](key), list[1](key)
		if a != score || b != total {
			t.Fatalf("pulse(%d) got %d, %d, want %d, %d", key, a, b, score, total)
		}
	}
	// Interleaving makes leaks of either the captured local or the promoted
	// field visible even when both instances were initialized identically.
	pulse(original, 1, 42, 15)
	pulse(replay, 2, 48, 17)
	pulse(original, 2, 51, 19)
	pulse(replay, 1, 51, 19)
}
