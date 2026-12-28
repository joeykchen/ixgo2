package image

import (
	"bytes"
	"go/token"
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

func TestRetainedCallbacks(t *testing.T) {
	const (
		inner  = "func...([]int,)(int,)"
		middle = "func(" + inner + ",)()"
		result = "func(string,)(bool,)"
		outer  = "func(" + middle + "," + inner + ",)(" + result + ",)"
		tagged = `func(struct{"N"false"func()()"int;},)()`
	)
	ids := map[string]int{outer: 999999, middle: 41, inner: 7, result: 8, tagged: 12, "func()()": 5}
	funcs := []engine.FunctionImage{
		{Signatures: []int{5, 0, ids[outer]}},
		{Signatures: []int{0, ids[tagged]}},
	}
	want := bytecode.Entries(map[string]int{outer: 999999, middle: 41, inner: 7, result: 8, tagged: 12})
	if got := retainedCallbacks(ids, funcs); !reflect.DeepEqual(got, want) {
		t.Fatalf("retained callbacks = %#v, want %#v", got, want)
	}
	if got := retainedCallbacks(ids, []engine.FunctionImage{{Signatures: []int{5, 0}}}); got != nil {
		t.Fatalf("function identity retained a callback: %v", got)
	}
}

// Older closed images carried unused callbacks even after the last function
// accepting them had been removed. Only a new entry selection may trim them.
func TestRepublishCallbackTable(t *testing.T) {
	img := Program{
		Target:      "linux/amd64",
		Names:       bytecode.Entries(map[string]engine.Reg{"Run": 0}),
		CallbackIDs: bytecode.Entries(map[string]int{"func()()": 1}),
		Functions: []engine.FunctionImage{{
			Name: "Run", Qualified: "Run", Size: 1,
			Code:      []engine.Instruction{{Op: engine.OpReturn}, {Op: engine.OpUnwind}},
			Locations: []token.Pos{0, 0},
		}},
	}
	data, err := Encode(token.NewFileSet(), &img)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(data, engine.LoadOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	trimmed, err := Marshal(p, []string{"Run"})
	if err != nil {
		t.Fatal(err)
	}
	var got Program
	if _, err := Decode(trimmed, &got); err != nil || got.CallbackIDs != nil {
		t.Fatal(err, got.CallbackIDs)
	}
	if full, err := Marshal(p, nil); err != nil || !bytes.Equal(full, data) {
		t.Fatal("changed original image", err)
	}
}

func TestRemapBorrowedCode(t *testing.T) {
	code := []engine.Instruction{{Op: engine.OpCall, A: 1}, {Op: engine.OpGo, A: 1}, {Op: engine.OpReturn, A: 1}}
	img := Program{Functions: []engine.FunctionImage{{Code: code}}, FunctionIDs: map[engine.Reg]engine.Reg{1: 0}}
	data, err := Encode(token.NewFileSet(), &img)
	if err != nil {
		t.Fatal(err)
	}
	var got Program
	if _, err := Decode(data, &got); err != nil {
		t.Fatal(err)
	}
	for i, in := range code {
		if in.A != 1 || got.Functions[0].Code[i].A != []uint16{0, 0, 1}[i] {
			t.Fatal("remapped the live program or changed the wrong operand")
		}
	}
}
