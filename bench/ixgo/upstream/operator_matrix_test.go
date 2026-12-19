package upstream

import (
	"fmt"
	"go/ast"
	"strings"
	"testing"

	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func operatorMatrix(t *testing.T, name string, loops int) string {
	block := fixtureBlock(t, "instruction_test.go", name)
	for j, stmt := range block.List {
		if _, ok := stmt.(*ast.RangeStmt); ok {
			loops--
			if loops == 0 {
				return sourceGenerator(t, block.List[:j+1], "", "source")()
			}
		}
	}
	t.Fatalf("%s: missing matrix generator", name)
	return ""
}

func TestReplayOperatorMatrix(t *testing.T) {
	for _, tc := range []struct {
		test, prefix string
		loops, count int
	}{
		{"TestUnaryDescriptionTypeMatrix", "unary", 1, 96},
		{"TestBinaryDescriptionMatrix", "binary", 2, 2616},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := operatorMatrix(t, tc.test, tc.loops)
			if strings.Count(src, "func "+tc.prefix) != tc.count {
				t.Fatal("entry count", strings.Count(src, "func "+tc.prefix))
			}
			names := make([]string, tc.count)
			for j := range names {
				names[j] = fmt.Sprintf("%s%d", tc.prefix, j)
			}
			checkMatrix(t, map[string]string{"program.go": src}, names, 1)
		})
	}
}

func checkMatrix(t *testing.T, files map[string]string, names []string, results int) {
	t.Helper()
	ref := receiverReference(t, "main", files)
	opt := compiler.Options{ScalarType: reflectx.NamedTypeOf}
	p, err := opt.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	instances := []*x.Instance{matrixInstance(t, p), matrixInstance(t, reloadProgram(t, p, opt))}
	for _, name := range names {
		rv, err := ref.RunFunc(name)
		if err != nil {
			t.Fatal(name, err)
		}
		want := typedValue(rv, results)
		for index, i := range instances {
			fn, err := i.Bind(name)
			if err != nil {
				t.Fatal(name, err)
			}
			for _, budget := range []int{limit, 1} {
				got, err := invoke(fn, budget)
				if err != nil {
					t.Fatal(name, "loaded", index == 1, budget, err)
				}
				if value := typedValue(got.Interface(), results); value != want {
					t.Fatalf("%s loaded=%t budget=%d: got %s want %s", name, index == 1, budget, value, want)
				}
			}
		}
	}
}

func matrixInstance(t *testing.T, p *x.Program) *x.Instance {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return i
}
