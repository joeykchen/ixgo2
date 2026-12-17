package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Each load benchmark starts with a range over sizes. The first three
// statements declare the builder, write the header and emit declarations.
func loadInputs(t testing.TB, file, name string, sizes []int, run func(int, string)) {
	t.Helper()
	outer := fixtureSizes(t, file, name, sizes)
	body := outer.Body.List
	if len(body) < 3 {
		t.Fatal("missing builder")
	}
	if _, ok := body[2].(*ast.ForStmt); !ok {
		t.Fatal("missing declaration loop")
	}
	generate := sourceGenerator(t, body[:3], types.ExprString(outer.Value)+" int", "src")
	for _, n := range sizes {
		run(n, generate(n))
	}
}

var layoutLoad = loadBenchmark{"context_test.go", "BenchmarkExternalLayoutPaths", []int{0, 1, 100}, layoutLoadProbe}

func layoutLoadProbe(size int) string {
	// The first failure reports the function index and the failing type.
	var probe strings.Builder
	probe.WriteString("package main\nfunc Probe()(int,int){\n")
	for j := range 100 {
		a, b := 0, 0
		if j < size {
			a, b = 8, 12
		}
		fmt.Fprintf(&probe, "if f%d(int64(0)) != %d { return %d,1 }\n", j, a, j)
		fmt.Fprintf(&probe, "if f%d([3]uint32{}) != %d { return %d,2 }\n", j, b, j)
	}
	probe.WriteString("return -1,-1\n}")
	return probe.String()
}

func TestReplayLayoutLoad(t *testing.T) {
	layoutLoad.inputs(t, func(size int, src string) {
		t.Run(fmt.Sprint(size), func(t *testing.T) { checkLayoutAST(t, src, layoutLoadProbe(size), []any{-1, -1}) })
	})
}

func fixtureSizes(t testing.TB, file, name string, sizes []int) *ast.RangeStmt {
	t.Helper()
	block := fixtureBlock(t, file, name)
	outer := block.List[0].(*ast.RangeStmt)
	params := outer.X.(*ast.CompositeLit)
	var counts []int
	for _, item := range params.Elts {
		n, err := strconv.Atoi(types.ExprString(item))
		if err != nil {
			t.Fatal(err)
		}
		counts = append(counts, n)
	}
	if !slices.Equal(counts, sizes) {
		t.Fatalf("%s inputs changed: %v", name, counts)
	}
	return outer
}
