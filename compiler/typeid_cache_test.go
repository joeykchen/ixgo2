package compiler

import (
	"github.com/joeykchen/ixgo2/internal/engine"
	"testing"
)

func TestTypeIDCacheKeepsIdenticalCallbackTypesUnified(t *testing.T) {
	p, err := Compile("types.go", `package main
 type A int
 type Alias = A
 func one(fn func(x A)) {}
 func two(fn func(x Alias)) {}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	code := engine.CodeOf(p)
	one, ok := code.Names["one"]
	if !ok {
		t.Fatal("missing one")
	}
	two, ok := code.Names["two"]
	if !ok {
		t.Fatal("missing two")
	}
	gotOne, gotTwo := code.Funcs[one].Input(0).Callback, code.Funcs[two].Input(0).Callback
	if gotOne == 0 || gotOne != gotTwo {
		t.Fatalf("callback IDs: %d, %d", gotOne, gotTwo)
	}
}
