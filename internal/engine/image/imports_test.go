package image

import (
	"go/token"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestImportsCollectsFunctionHosts(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{
		Code:      []bytecode.Instruction{{}},
		Locations: []token.Pos{1},
		Calls:     []engine.HostCall{{Origin: engine.HostOrigin{Name: "fmt.Printf", External: true}}},
	}}}
	got, err := img.Imports()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"fmt.Printf"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("imports = %#v, want %#v", got, want)
	}
}

func TestImportsRejectsLocationMismatch(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{Code: []bytecode.Instruction{{}}, Locations: nil}}}
	if _, err := img.Imports(); err == nil {
		t.Fatal("Imports accepted mismatched locations")
	}
}

func TestImportsRejectsHostCallOutOfRange(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{
		Code:      []bytecode.Instruction{{Op: 69, A: 1}},
		Locations: []token.Pos{1},
	}}}
	if _, err := img.Imports(); err == nil {
		t.Fatal("Imports accepted an invalid host call")
	}
}

func TestImportsRejectsInvalidSelectArm(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{
		Code:      []bytecode.Instruction{{}},
		Locations: []token.Pos{1},
		Literals:  []engine.ImageLiteral{{Select: &bytecode.Select{Arms: []bytecode.SelectArm{{Code: bytecode.Instruction{Op: 0xffff}}}}}},
	}}}
	if _, err := img.Imports(); err == nil {
		t.Fatal("Imports accepted an invalid select arm")
	}
}
