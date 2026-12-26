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

func TestImportValidation(t *testing.T) {
	const host, call, invalid = 69, 84, 0xffff // Wire opcodes.
	arms := make([]bytecode.SelectArm, 2)
	code := []bytecode.Instruction{{Op: host}, {Op: call}, {}}
	img := Program{Functions: []engine.FunctionImage{{}, {
		Code:      code,
		Locations: []token.Pos{1, 2, 3},
		Calls:     []engine.HostCall{{}},
		Literals:  []engine.ImageLiteral{{Select: &bytecode.Select{Arms: arms}}},
	}}}

	// Check the scan alone, without building the result slice.
	var c importCollector
	if n := testing.AllocsPerRun(100, func() {
		if err := c.function(1, &img.Functions[1], len(img.Functions)); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Fatalf("validating instructions allocated %g times", n)
	}

	for _, tc := range []struct {
		in   bytecode.Instruction
		arm  bytecode.WireOpcode
		want string
	}{
		{bytecode.Instruction{Op: invalid}, 0, "ixgo2: invalid function #1 pc 2: ixgo2: invalid bytecode opcode 65535"},
		{bytecode.Instruction{Op: host, A: 1}, 0, "ixgo2: invalid host call at #1 pc 2 #1"},
		{bytecode.Instruction{Op: call, A: 2}, 0, "ixgo2: invalid function at #1 pc 2 #2"},
		{bytecode.Instruction{}, invalid, "ixgo2: invalid select arm 1: ixgo2: invalid bytecode opcode 65535"},
	} {
		code[2], arms[1].Code.Op = tc.in, tc.arm
		if _, err := img.Imports(); err == nil || err.Error() != tc.want {
			t.Fatalf("Imports error = %v, want %q", err, tc.want)
		}
	}
}
