//go:build instruction

package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Both fixtures construct source inside a nested t.Run. Preserve the exact
// input fragments, including the original repeat expression and loop bounds.
func gcInputStatements(t *testing.T, file, name string) []ast.Stmt {
	t.Helper()
	for node := range ast.Preorder(fixtureBlock(t, file, name)) {
		if b, ok := node.(*ast.BlockStmt); ok {
			for j, stmt := range b.List {
				if a, ok := stmt.(*ast.AssignStmt); ok && types.ExprString(a.Lhs[0]) == "source" {
					return b.List[j:]
				}
			}
		}
	}
	t.Fatal("missing source generator", name)
	return nil
}

func TestReplayLoadedGCMetadataIsolation(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch | ixgo.ExperimentalSupportGC | ixgo.SupportMultipleInterp
	code := gcInputStatements(t, "bytecode_test.go", "TestBytecodeGCMetadataIsolation")
	expr := types.ExprString(code[0].(*ast.AssignStmt).Rhs[0])
	generate := generateString(t, nil, "steps int", "fmt.Sprint("+strings.Replace(expr, "tc.steps", "steps", 1)+")")
	// maxEagerGCLivenessPCs is private. Use the same explicit stress size as
	// TestReplayLargeGCLivenessWork without inspecting either GC's row layout.
	for _, steps := range []int{1, 4096} {
		t.Run(fmt.Sprint(steps), func(t *testing.T) {
			src := generate(steps)
			if strings.Count(src, "s += *box(n)") != steps {
				t.Fatal("unexpected repeat count")
			}
			const file = "gc_metadata.go"
			p, err := compiler.Compile(file, src, nil)
			if err != nil {
				t.Fatal(err)
			}
			ref := loadContext(t, ixgo.NewContext(mode), src)
			wire, _ := exportProgram(t, ref)
			data, err := x.MarshalBytecode(p)
			if err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{limit, 1} {
				pairs := []instructionPair{{t, ref, matrixInstance(t, p), budget}}
				for _, validate := range []bool{true, true, false} {
					q, err := x.LoadBytecode(data)
					if err != nil {
						t.Fatal(err)
					}
					pairs = append(pairs, linkedPair(t, wire, ixgo.NewContext(mode), validate, q, budget))
				}
				for _, pair := range pairs {
					pair.checkLoadedInt("Run", 42*(steps+1), 42)
				}
			}
		})
	}
}

func TestReplayLoadedDescriptionModes(t *testing.T) {
	code := gcInputStatements(t, "instruction_test.go", "TestInstructionDescriptionModeIndependence")
	// generateString includes fmt and strings for the source generators.
	src := generateString(t, code[:3], "", "fmt.Sprint(strings.Clone(source))")()
	// Retain the script pointer on its own side of the host boundary.
	p, err := compiler.CompileFiles(map[string]string{
		"mode_independence.go": src,
		"check.go":             "package main; func Check(n int) int { return *work(n) }",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	loaded := cachedProgram(t, p)
	for _, desc := range []ixgo.Mode{0, ixgo.EnableInstructionDescriptions} {
		for _, plan := range []ixgo.Mode{0, ixgo.EnableGCExecutionPlan} {
			mode := ixgo.DisableMemo | ixgo.ExperimentalSupportGC | desc | plan
			ref := loadContext(t, ixgo.NewContext(mode), src)
			for _, prog := range []*x.Program{p, loaded} {
				for _, budget := range []int{limit, 1} {
					pair := instructionPair{t, ref, matrixInstance(t, prog), budget}
					want := *pair.run("work", 2).(*int)
					got := pair.call("Check", x.Int(2)).Int()
					if want != 1102 || got != want {
						t.Fatalf("mode=%v budget=%d ixgo=%d ixgo2=%d", mode, budget, want, got)
					}
				}
			}
		}
	}
}
