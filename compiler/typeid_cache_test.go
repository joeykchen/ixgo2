package compiler

import (
	"github.com/joeykchen/ixgo2/internal/engine"
	"testing"
)

func TestTypeIDCacheKeepsIdenticalTypesUnified(t *testing.T) {
	p, err := Compile("types.go", `package main
 type A int
 type Alias = A
 func one(x A) int { return int(x) }
 func two(x Alias) int { return int(x) }
 func Run() int { return one(1)+two(2) }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	var oneID, twoID int
	for _, fn := range engine.CodeOf(p).Funcs {
		if fn.Name == "one" {
			oneID = fn.SignatureID
		}
		if fn.Name == "two" {
			twoID = fn.SignatureID
		}
	}
	if oneID == 0 || twoID == 0 || oneID != twoID {
		t.Fatalf("signature IDs: %d, %d", oneID, twoID)
	}
}
