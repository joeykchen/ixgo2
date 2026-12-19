package upstream

import (
	"go/ast"
	"math"
	"slices"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// RunFunc takes the packed tail. Construct new slices for each execution,
// including distinct nil and non-nil empty arguments.
func variadicInputs(list *ast.FieldList) func() [][]ixgo2.Value {
	if list.NumFields() != 1 {
		return nil
	}
	tail, ok := list.List[0].Type.(*ast.Ellipsis)
	if !ok {
		return nil
	}
	if baseName(tail.Elt) == "int" {
		return func() [][]ixgo2.Value {
			return [][]ixgo2.Value{
				{ixgo2.Ints(nil)}, {ixgo2.Ints([]int{})}, {ixgo2.Ints([]int{100, 200, 300})},
			}
		}
	}
	iface, ok := tail.Elt.(*ast.InterfaceType)
	if baseName(tail.Elt) != "any" && (!ok || iface.Methods.NumFields() != 0) {
		return nil
	}
	return func() [][]ixgo2.Value {
		return [][]ixgo2.Value{
			{ixgo2.Anys(nil)}, {ixgo2.Anys([]any{})},
			{ixgo2.Anys([]any{math.Pi, "v1.0"})}, {ixgo2.Anys([]any{"hello world"})}, {ixgo2.Anys([]any{"Hello"})},
		}
	}
}

func TestReplayVariadicSamples(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		var want string
		switch s.Test {
		case "TestRegisterPatch", "TestPrebuildSSA":
			if s.Package == "main" {
				continue
			}
			want = "\n\n3.141592653589793 v1.0\nhello world\nHello\n"
		case "TestLinknameSource", "TestLinknameExtern":
			if s.Package != "pkg" {
				continue
			}
			want = "int:600"
		case "TestNamedBindingsIndependentOfMembers":
			want = "int:43"
		default:
			continue
		}
		r := replay(s, report)
		if r.Status != "match" || len(r.Calls) != 1 {
			t.Errorf("%s: %+v", s.Test, r)
			continue
		}
		got := r.Calls[0].Reference
		if got.Print != want && !slices.Contains(got.Values, want) {
			t.Errorf("%s: %+v", s.Test, got)
		}
	}
}
