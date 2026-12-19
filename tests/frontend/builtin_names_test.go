package frontend_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
)

func TestBuiltinNames(t *testing.T) {
	for path, symbol := range map[string]string{"bytes": "Equal", "os": "Exit", "strings": "Contains", "reflect": "TypeOf", "errors": "New"} {
		names := compiler.BuiltinNames(path)
		if !slices.IsSorted(names) || !slices.Contains(names, symbol) {
			t.Fatalf("%s missing %s: %v", path, symbol, names)
		}
		clear(names)
		if !slices.Contains(compiler.BuiltinNames(path), symbol) {
			t.Fatal("shared names")
		}
	}
	if names := compiler.BuiltinNames("test/missing"); len(names) != 0 {
		t.Fatal(names)
	}
}
func TestIsReservedPackage(t *testing.T) {
	for path, want := range map[string]bool{"": true, "unsafe": true, "bytes": true, "sync/atomic": true, "math": false, "errors": false, "reflect": false, "math/rand/v2": true, "hash/maphash": true, "example.org/sdk": false} {
		if compiler.IsReservedPackage(path) != want {
			t.Errorf("IsReservedPackage(%q): want %t", path, want)
		}
	}
}
