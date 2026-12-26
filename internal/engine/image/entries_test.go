package image

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestFunctionIndexRejectsInvalidOptionalFunction(t *testing.T) {
	x := functionIndex{
		ids:      make(map[engine.Reg]engine.Reg),
		original: []*engine.Function{{}},
	}
	for _, id := range []int{-1, 2} {
		got := id
		if err := x.optional(&got, "test"); err == nil {
			t.Fatalf("optional function %d was accepted", id)
		}
	}
}

func TestRetainedFunctionNames(t *testing.T) {
	names := map[string]engine.Reg{"z": 2, "a": 0, "drop": 1}
	ids := map[engine.Reg]engine.Reg{0: 1, 2: 0}
	want := []bytecode.Entry[engine.Reg]{{Key: "a", Value: 1}, {Key: "z", Value: 0}}
	if got := retainedFunctionNames(names, ids); !reflect.DeepEqual(got, want) {
		t.Fatalf("retained names = %#v, want %#v", got, want)
	}
}

func TestRemapBorrowedCode(t *testing.T) {
	code := []engine.Instruction{{Op: engine.OpCall, A: 1}, {Op: engine.OpGo, A: 1}}
	x := functionIndex{ids: map[engine.Reg]engine.Reg{1: 0}}
	fn := engine.FunctionImage{Code: code}
	if err := x.rewrite(0, &fn); err != nil {
		t.Fatal(err)
	}
	for i, in := range code {
		if in.A != 1 || fn.Code[i].A != 0 {
			t.Fatal("remapped the live program or missed an edge")
		}
	}
	x.ids[1] = 1
	fn.Code = code
	if err := x.rewrite(0, &fn); err != nil || &fn.Code[0] != &code[0] {
		t.Fatal("cloned unchanged instructions", err)
	}
}
