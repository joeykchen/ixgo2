package image

import (
	"go/token"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestImportsCollectsFunctionHosts(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{
		Code:      []engine.Instruction{{Op: vm.Move}},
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
	img := Program{Functions: []engine.FunctionImage{{Code: []engine.Instruction{{Op: vm.Move}}, Locations: nil}}}
	if _, err := img.Imports(); err == nil {
		t.Fatal("Imports accepted mismatched locations")
	}
}

func TestImportValidation(t *testing.T) {
	const host, call, invalid = vm.Host, engine.OpCall, 0xffff
	arms := make([]engine.SelectArm, 2)
	for i := range arms {
		arms[i].Op = engine.OpChanSend
	}
	code := []engine.Instruction{{Op: host}, {Op: call}, {Op: vm.Move}}
	img := Program{Functions: []engine.FunctionImage{{}, {
		Code:      code,
		Locations: []token.Pos{1, 2, 3},
		Calls:     []engine.HostCall{{}},
		Literals:  []engine.ImageLiteral{{Select: &engine.Selection{Arms: arms}}},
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
		in   engine.Instruction
		arm  engine.Opcode
		want string
	}{
		{engine.Instruction{Op: invalid}, 0, "ixgo2: invalid function #1 pc 2: ixgo2: invalid bytecode opcode 65535"},
		{engine.Instruction{Op: host, A: 1}, 0, "ixgo2: invalid host call at #1 pc 2 #1"},
		{engine.Instruction{Op: call, A: 2}, 0, "ixgo2: invalid function at #1 pc 2 #2"},
		{engine.Instruction{Op: vm.Move}, invalid, "ixgo2: invalid select arm 1: ixgo2: invalid bytecode opcode 65535"},
	} {
		code[2], arms[1].Op = tc.in, tc.arm
		if _, err := img.Imports(); err == nil || err.Error() != tc.want {
			t.Fatalf("Imports error = %v, want %q", err, tc.want)
		}
	}
}

func TestImportsReportsScriptReflection(t *testing.T) {
	img := Program{Functions: []engine.FunctionImage{{
		Code:      []engine.Instruction{{Op: engine.OpNativeQuery}},
		Locations: []token.Pos{1},
		Literals:  []engine.ImageLiteral{{Index: 0, Query: "(reflect.Value).Int"}},
	}}}
	req, err := img.requirements()
	if err != nil {
		t.Fatal(err)
	}
	if !req.ScriptReflection || len(req.Hosts) != 0 {
		t.Fatalf("requirements = %+v", req)
	}
}
