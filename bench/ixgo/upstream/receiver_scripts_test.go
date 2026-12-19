package upstream

import (
	"os"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	x "github.com/joeykchen/ixgo2/runtime"
)

const (
	memoGraph      = "TestReceiverMemoNeedsRecursiveGraph"
	memoHelper     = "TestReceiverHelperCache"
	memoPointer    = "TestReceiverCacheCanonicalPointer"
	memoBuilder    = "buildReceiverPackage"
	memoEdges      = "TestReceiverAnalysisSafetyEdges"
	memoTransforms = "TestReceiverDebugTransformAnalysis"
	borrowedSlot   = "TestNewInterpFailurePreservesBorrowedMethodSlots"
	wireMethod     = "TestBytecodeAdditionalTypeRoundTrips"
	genericBase    = "TestIsGenericMethod"
	autoGame       = "TestCustomAutoLambdas"
	scopeGame      = "TestContextLookupClass"
	patchGame      = "patch_data"
)

// Bind unmodified library scripts directly. Each group shares the initial
// field values, never the live receiver. Observe a field for mutating void calls.
var receiverInputs = func() map[string][]methodInput {
	inputs := map[string][]methodInput{}
	add := func(test, recv, names string, fields []x.Value, observe string) {
		for _, name := range strings.Fields(names) {
			inputs[test] = append(inputs[test], methodInput{test: test, recv: recv, name: name, fields: fields, observe: observe})
		}
	}
	wrapped := []x.Value{x.Int(40)}
	add(sccpTest, "T", "Double", nil, "")
	add(lookupTest, "T", "Add", nil, "")
	add(lookupTest, "*T", "Add Inc", nil, "")
	add(lookupTest, "Wrapped", "Add", wrapped, "")
	add(lookupTest, "*Wrapped", "Inc", wrapped, "")
	add(releaseTest, "Item", "Value", nil, "")
	add(promotionTest, "Wrapped", "Add", nil, "")
	add(privateTest, "hidden", "Add", nil, "")
	add(equivalentTest, "T", "Add", nil, "")
	add(stackMethodTest, "T", "Add", nil, "")
	add(borrowedSlot, "T", "Value", nil, "")
	add(wireMethod, "N", "M", nil, "")

	empty, counter := []x.Value{}, []x.Value{x.Int(2)}
	state := []x.Value{x.Int(2), x.Bool(true), x.String("abc")}
	add(memoGraph, "T", "Next Chain Wrap Rec Help A B", empty, "")
	add(memoHelper, "Base", "Value", empty, "")
	add(memoHelper, "Other", "Next", empty, "")
	add(memoHelper, "*S", "A B Wrap", []x.Value{x.Record(), x.Int(2), x.Int(7)}, "")
	add(memoPointer, "*S", "One Two", counter, "")
	add(memoBuilder, "*S", "Helper Rec", counter, "V")
	add(memoEdges, "*Number", "Bad", nil, "")
	add(memoEdges, "Value", "Bad", counter, "")
	add(memoEdges, "*S", "Loop LocalBad RemoteIndex ChannelParameter ReadGlobal WriteInput ReadInput", state, "V")
	add(memoEdges, "*S", "BoolResult StringField", state, "")
	add(memoEdges, "*S", "BoolStore", state, "Flag")
	add(memoEdges, "*S", "FieldPointer", state, "V")
	add(memoEdges, "*S", "Convert StringResult Phi", state, "")
	add(memoTransforms, "*S", "Add Neg Invert Double Assign Reverse", counter, "V")
	add(memoTransforms, "*S", "Float", counter, "")

	add(genericBase, "Base", "Value", empty, "")
	add(genericBase, "*Base", "Pointer", empty, "")
	outer := []x.Value{x.Record()}
	add(genericBase, "Outer", "Value", outer, "")
	add(genericBase, "*Outer", "Pointer", outer, "")
	add(autoGame, "*MyGame", "Main Step", empty, "")
	add(scopeGame, "*Game", "Main", empty, "")
	add(patchGame, "*Point", "Info", []x.Value{x.Int(2), x.Int(3)}, "")
	return inputs
}()

// A test may contain both a library and its caller, or a second
// deliberately invalid package. Bind only the defining script.
func scriptReceiverInputs(s corpus.Script, test string) []methodInput {
	switch s.Path {
	case "memo/check_test.go", "internal/bytecode/types_test.go", "typeparam_method_test.go":
		test = s.Test
	case methodReleaseFile:
		if s.Test == borrowedSlot && !strings.Contains(s.Source, "func Missing()") {
			test = s.Test
		}
	case gshTests:
		switch {
		case s.Test == autoGame && s.Package == "tspx", s.Test == scopeGame && s.Package == "scoped", s.Test == patchGame && s.Package == "gsh":
			test = s.Test
		default:
			return nil
		}
	}
	return receiverInputs[test]
}

// Build fresh pointer/channel inputs for each interpreter and each budget.
func (m methodInput) sample() probe {
	p := probe{results: 1}
	ns := []int{0, 1, 5}
	switch m.test {
	case releaseTest, sccpTest, genericBase, scopeGame, borrowedSlot, patchGame:
		ns = nil
	case autoGame:
		if m.name == "Main" {
			ns = nil
		}
	case stackMethodTest:
		ns = []int{2, 3}
	case lookupTest, privateTest, promotionTest, equivalentTest:
		ns = []int{2}
	case memoGraph:
		ns = append(ns, 9)
	case memoBuilder:
		ns[2] = 2
	case memoEdges:
		switch m.name {
		case "RemoteIndex":
			ns = ns[:2]
		case "Bad":
			ns = nil
		}
	}
	if ns == nil {
		p.bound = [][]x.Value{nil}
	}
	for _, n := range ns {
		args := []x.Value{x.Int(n)}
		switch m.name {
		case "ChannelParameter":
			p.params = []string{"chan int"}
			c := make(chan int, 1)
			c <- n + 1
			args[0] = x.Chan(c)
		case "WriteInput", "ReadInput":
			p.params = []string{"int", "*int"}
			q := 3
			args = append(args, x.Pointer(&q))
		}
		p.bound = append(p.bound, args)
	}
	return p
}

func TestReplayReceiverScripts(t *testing.T) {
	report := scanCorpus(t)
	expected := map[string]int{
		memoGraph: 7, memoHelper: 5, memoPointer: 2, memoBuilder: 2, memoEdges: 16, memoTransforms: 7,
		wireMethod: 1, genericBase: 4, autoGame: 2, scopeGame: 1, patchGame: 1, borrowedSlot: 1,
	}
	checks := map[string]string{
		"*S.Wrap":       "int:7 int:12 int:112",
		"T.Rec":         "int:0 int:1 int:5 int:34",
		"*S.Rec":        "int:6 int:171 int:375687",
		"*S.WriteInput": "*arg1=int:0 int:2 *arg1=int:1 int:3 *arg1=int:5 int:8",
		"*S.BoolStore":  "bool:false bool:true bool:true",
	}
	for _, s := range report.Scripts {
		if len(scriptReceiverInputs(s, "")) == 0 {
			continue
		}
		t.Run(s.Test, func(t *testing.T) {
			r := replay(s, report)
			if r.Status != "match" || len(r.Calls) != expected[s.Test] {
				t.Fatalf("%+v", r)
			}
			for _, c := range r.Calls {
				if want, ok := checks[c.Name]; ok && strings.Join(c.Reference.Values, " ") != want {
					t.Errorf("%s: %v, want %s", c.Name, c.Reference.Values, want)
				}
				if c.Status != "match" || len(c.Reference.Values) == 0 || s.Test == patchGame && c.Reference.Print != "2 3\n" {
					t.Errorf("%+v", c)
				}
			}
		})
		delete(expected, s.Test)
	}
	if os.Getenv("IXGO_SUITE") != "local" {
		delete(expected, borrowedSlot)
	}
	if len(expected) > 0 {
		t.Error("missing scripts", expected)
	}
}
