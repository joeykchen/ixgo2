package upstream

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Read the table and the surrounding source literals from the same loop.
// The benchmark's entries are {name, code}; the tests use []string.
func receiverBodies(t *testing.T, test string, count int) []string {
	t.Helper()
	loop := fixtureBlock(t, "interp_memo_test.go", test).List[0].(*ast.RangeStmt)
	elts := loop.X.(*ast.CompositeLit).Elts
	if len(elts) != count {
		t.Fatalf("%s has %d variants, want %d", test, len(elts), count)
	}
	for node := range ast.Preorder(loop.Body) {
		pair, ok := node.(*ast.BinaryExpr)
		if !ok || pair.Op != token.ADD {
			continue
		}
		left, ok := pair.X.(*ast.BinaryExpr)
		if !ok || left.Op != token.ADD {
			continue
		}
		prefix, suffix := fixtureString(t, left.X), fixtureString(t, pair.Y)
		if !strings.HasPrefix(prefix, "package main") {
			t.Fatal("unexpected source", test)
		}
		sources := make([]string, len(elts))
		for j, elt := range elts {
			if item, ok := elt.(*ast.CompositeLit); ok {
				elt = item.Elts[1]
			}
			sources[j] = prefix + fixtureString(t, elt) + suffix
		}
		return sources
	}
	t.Fatalf("missing source expression in %s", test)
	return nil
}

// The effect-rejection tests inspect internal plans in ixgo. Observe the
// actual writes instead, without changing any of the tested script bodies.
const accumulatorProbe = `package main
func probe(alias bool)(int,int,int){
 a,b,p:=2,3,5
 q:=&a
 if alias {q=&p}
 f(6,q,&b,&p)
 return a,b,p
}`
const unsafeReceiverProbe = `package main
func probe(alias bool)(int,int,int,int,bool,int) {
 count,other=0,S{}
 a:=2
 p:=&S{v:3,ref:&a}
 q:=&a
 if alias{q=&p.v}
 v:=p.f(5,q)
 return v,p.v,a,count,p.ref!=&a,other.v
}`

func TestReplayReceiverFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		variants int
		inputs   [][]int
		probe    string
	}{
		{"TestInterpreterReceiverAdditiveRejections", 9, [][]int{{6, -2}, {6, 3}}, ""},
		{"TestInterpreterReceiverAffineRejections", 6, [][]int{{5, 0, 2}, {5, -2, 2}, {5, 3, 2}}, ""},
		{"TestInterpreterReceiverTransformFallback", 14, [][]int{{5, 0, 2}, {5, 3, 2}, {5, 127, 2}}, ""},
		{"BenchmarkInterpreterReceiverOperators", 2, [][]int{{14}}, ""},
		{"TestInterpreterReceiverSafety", 7, [][]int{{4}}, unsafeReceiverProbe},
		{"TestInterpreterAccumulatorRejectsEffects", 3, nil, accumulatorProbe},
	} {
		for j, src := range receiverBodies(t, tc.name, tc.variants) {
			t.Run(fmt.Sprintf("%s/%d", tc.name, j), func(t *testing.T) {
				files := map[string]string{"main.go": src}
				if tc.probe != "" {
					files["probe.go"] = tc.probe
				}
				checkReceiverFallback(t, files, tc.inputs)
			})
		}
	}
}

type receiverObservation struct {
	name   string
	args   []x.Value
	value  any
	output string
	fault  bool
}

func observeReceiver(t *testing.T, files map[string]string, inputs [][]int) []receiverObservation {
	t.Helper()
	var out bytes.Buffer
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.DisableMemo)
	ctx.SetPrintOutput(&out)
	ref, err := loadReferenceFiles(ctx, "main", files)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	var calls []receiverObservation
	observe := func(name string, args ...x.Value) {
		out.Reset()
		value, err := ref.RunFunc(name, nativeArgs(args)...)
		fault := name == "run" && strings.Contains(files["main.go"], "*p.ref")
		if fault != (err != nil) || err != nil && !strings.Contains(err.Error(), "nil pointer") {
			t.Fatalf("ixgo %s: %v", name, err)
		}
		if tuple, ok := value.(ixgo.Tuple); ok {
			value = []any(tuple)
		}
		calls = append(calls, receiverObservation{name, args, value, out.String(), fault})
	}
	for _, input := range inputs {
		args := make([]x.Value, len(input))
		for j, v := range input {
			args[j] = x.Int(v)
		}
		observe("run", args...)
	}
	if files["probe.go"] != "" {
		observe("probe", x.Bool(false))
		observe("probe", x.Bool(true))
	}
	return calls
}

func checkReceiverFallback(t *testing.T, files map[string]string, inputs [][]int) {
	t.Helper()
	calls := observeReceiver(t, files, inputs)
	var out bytes.Buffer
	h := x.PrintBindings(&out)
	for _, memo := range []bool{false, true} {
		opts := compiler.Options{Memoize: memo}
		p, err := opts.CompileFiles(files, h)
		if err != nil {
			t.Fatal(err)
		}
		data, err := x.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		q, err := opts.LoadBytecode(data, h)
		if err != nil {
			t.Fatal(err)
		}
		for _, program := range []*x.Program{p, q} {
			for _, budget := range []int{limit, 1} {
				vm := matrixInstance(t, program)
				for _, c := range calls {
					out.Reset()
					got, err := instructionCall(t, vm, budget, c.name, c.args...)
					if c.fault {
						if err == nil || !strings.Contains(err.Error(), "nil pointer") {
							t.Fatal("expected nil pointer panic", err)
						}
						continue
					}
					if err != nil || !reflect.DeepEqual(c.value, got.Interface()) || out.String() != c.output {
						t.Fatalf("%s memo=%t budget=%d ixgo=%v out=%q ixgo2=%v err=%v out=%q", c.name, memo, budget, c.value, c.output, got.Interface(), err, out.String())
					}
				}
			}
		}
	}
}
