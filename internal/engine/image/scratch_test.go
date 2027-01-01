package image

import (
	"go/token"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestRecycleLoad(t *testing.T) {
	plan := &bytecode.ClassPlan{Works: []bytecode.Class{{Name: "Job"}}}
	inits := []engine.Reg{1}
	img := &Program{
		Target: "one", Classes: plan, Init: inits,
		Functions: []engine.FunctionImage{{Name: "first"}, {Name: "last"}},
	}
	records := img.Functions
	if !img.resetForLoad() || img.Target != "" || len(img.Functions) != 0 || cap(img.Functions) != 2 {
		t.Fatal("loader kept image data")
	}
	if img.Classes != nil || len(plan.Works) != 1 || plan.Works[0].Name != "Job" {
		t.Fatal("recycling must drop the class plan without clearing its contents")
	}
	if img.Init != nil || inits[0] != 1 {
		t.Fatal("recycling must drop initializer IDs without clearing their contents")
	}
	for i := range records {
		if !reflect.ValueOf(records[i]).IsZero() {
			t.Fatalf("record %d still holds image data", i)
		}
	}
	img.Functions = make([]engine.FunctionImage, 0, maxCachedFunctions+1)
	if img.resetForLoad() {
		t.Fatal("retained oversized table")
	}
}

func TestDecodeFunctionWindows(t *testing.T) {
	src := Program{Functions: make([]engine.FunctionImage, 32)}
	for j := range src.Functions {
		src.Functions[j] = engine.FunctionImage{
			Params: []engine.Kind{engine.Integer}, Results: []engine.Kind{engine.Text},
			Code:       []engine.Instruction{{Op: engine.OpReturn, D: engine.Reg(j)}},
			Locations:  []token.Pos{token.Pos(j)},
			Literals:   []engine.ImageLiteral{{Text: "literal", Int: j}},
			Refs:       []engine.DebugRef{{Name: "local", Src: engine.Reg(j)}},
			Signatures: []int{j, 0},
		}
	}
	src.Functions[3].Params = nil
	src.Functions[4].Params = []engine.Kind{}
	raw, err := Encode(token.NewFileSet(), &src)
	if err != nil {
		t.Fatal(err)
	}
	var left, right Program
	for _, img := range []*Program{&left, &right} {
		if _, err := Decode(raw, img); err != nil {
			t.Fatal(err)
		}
	}
	clear(raw)
	for j, f := range left.Functions {
		if cap(f.Code) != len(f.Code) || cap(f.Locations) != len(f.Locations) ||
			cap(f.Params) != len(f.Params) || cap(f.Results) != len(f.Results) ||
			cap(f.Refs) != len(f.Refs) || cap(f.Literals) != len(f.Literals) ||
			cap(f.Signatures) != len(f.Signatures) {
			t.Fatalf("function %d can overwrite a neighboring window", j)
		}
	}
	if !reflect.DeepEqual(left, src) {
		t.Fatal("decoded data retained the input or changed a field")
	}
	left.Functions[0].Code[0].D++
	left.Functions[0].Signatures[0]++
	left.Functions[0].Literals[0].Text = "other"
	if !reflect.DeepEqual(right, src) {
		t.Fatal("decoders shared mutable storage")
	}
}
