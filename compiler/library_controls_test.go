package compiler

import (
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestBindLibraryControlsMarksFormatPackage(t *testing.T) {
	c := compiler{compilation: &compilation{hosts: make(map[types.Object]declaredHost)}}
	pkg := types.NewPackage("fmt", "fmt")
	c.bindLibraryControls(pkg)
	if c.formatPackage != pkg {
		t.Fatalf("format package = %v, want %v", c.formatPackage, pkg)
	}
}

func TestLibraryControlsTable(t *testing.T) {
	for _, tc := range []struct {
		pkg, name string
		want      engine.Opcode
	}{
		{"runtime", "registerFinalizer", engine.OpSetFinalizer},
		{"runtime", "capture", engine.OpCapturePCs},
		{"runtime", "stack", engine.OpStack},
		{"runtime", "lookup", engine.OpLookupPC},
		{"sync", "acquire", engine.OpAcquire},
		{"os", "acquire", engine.OpAcquire},
		{"iter", "switchStack", engine.OpSwitchStack},
	} {
		t.Run(tc.pkg+"/"+tc.name, func(t *testing.T) {
			got, ok := libraryControls[tc.pkg][tc.name]
			if !ok || got != tc.want {
				t.Fatalf("library control = %v, %v, want %v", got, ok, tc.want)
			}
		})
	}
}

func TestLibraryControlsTableLeavesOrdinaryPackagesEmpty(t *testing.T) {
	if got := libraryControls["fmt"]; got != nil {
		t.Fatalf("fmt controls = %#v, want nil", got)
	}
}
