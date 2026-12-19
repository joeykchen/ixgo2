package upstream

import (
	"go/ast"
	"go/types"

	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

// Observe a returned function by invoking it and a pointer by reading
// its pointee. In either case preserve nil as a distinct result.
func (p *probe) indirectResult(sig *ast.FuncType, named map[string]*ast.TypeSpec, src string) bool {
	if p.results != 1 || named["int"] != nil {
		return false
	}
	result := types.ExprString(sig.Results.List[0].Type)
	if result != "*int" {
		p.closure = result == "func() int"
		return p.closure
	}
	if p.literal != nil && p.literal.pointer {
		return true // the nil array input already has a panic-only wrapper
	}
	if sig.Params.NumFields() != 1 || types.ExprString(sig.Params.List[0].Type) != "int" {
		return false
	}
	p.deref = freshName(src, "__replayDeref_"+p.name)
	return true
}

func pointee(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func checkSingleCall(t *testing.T, r row, entry string, want []string) {
	t.Helper()
	checkResults(t, r, map[string][]string{entry: want})
}

func TestReplayPointerResults(t *testing.T) {
	report := scanCorpus(t)
	want := map[string][]string{
		"gcLivenessSource":                          {"int:0", "int:1", "int:35", "int:5", "int:0"},
		"TestGCLivenessModesProduceSameCleanupSets": {"int:1", "int:1", "int:19", "int:2", "int:1"},
	}
	for _, s := range report.Scripts {
		if s.Path != "gc_liveness_test.go" || want[s.Test] == nil {
			continue
		}
		t.Run(s.Test, func(t *testing.T) {
			checkSingleCall(t, replay(s, report), "work", want[s.Test])
		})
		delete(want, s.Test)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func TestPointerNilResult(t *testing.T) {
	src := `package main
 const __replayDeref_ptr=7
 func ptr(n int)*int{if n==0{return nil};n--;return &n}`
	s := corpus.Script{Source: src, Package: "main"}
	checkSingleCall(t, replay(s, &corpus.Report{}), "ptr", []string{"<nil>:<nil>", "int:0", "int:4", "int:1", "int:-2"})
}
