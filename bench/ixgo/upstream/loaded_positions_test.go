//go:build instruction

package upstream

import (
	"bytes"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Unrelated native builtins in the test process cannot be exported as debug objects.
const positionMode = bytecodeCheckMode | ixgo.DisableCustomBuiltin

func positionProgram(t *testing.T, file, src string) *x.Program {
	t.Helper()
	p, err := compiler.Compile(file, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReplayLoadedDebugAndPositions(t *testing.T) {
	const file = "debug_bytecode.go"
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeDebugAndPositions")
	var line int
	type snapshot struct {
		offset token.Pos
		value  any
	}
	var values []snapshot
	observe := func(d *ixgo.DebugInfo) {
		if pos := d.Position(); pos.Filename == file {
			line = pos.Line
		}
		if v, z, ok := d.AsVar(); ok && v.Name() == "x" {
			values = append(values, snapshot{d.Pos() - v.Pos(), z})
		}
	}
	c := ixgo.NewContext(positionMode)
	c.SetDebug(observe)
	original, err := c.LoadInterp(file, src)
	if err != nil {
		t.Fatal(err)
	}
	defer original.UnsafeRelease()
	ctx := ixgo.NewContext(positionMode)
	ctx.SetDebug(observe)
	ref, err := exported(t, original)(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	for _, i := range []*ixgo.Interp{original, ref} {
		line, values = 0, nil
		result, err := i.RunFunc("Run")
		if err != nil || result != 42 || line != 2 || !slices.Equal(values, []snapshot{{0, 40}, {7, 42}, {20, 42}}) {
			t.Fatal(result, err, line, values)
		}
	}

	// Compare the three values and their offsets from the declaration.
	// Preserve every ixgo2 instruction position across serialization.
	p := positionProgram(t, file, src)
	var before []token.Position
	for _, program := range []*x.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 1} {
			i, err := program.New()
			if err != nil {
				t.Fatal(err)
			}
			var got []token.Position
			var reads []snapshot
			i.SetDebug(func(d x.DebugInfo) {
				if d.Position.Filename != file || d.Position.Line != line {
					t.Errorf("unexpected position %s", d.Position)
				}
				got = append(got, d.Position)
				if v, z, ok := compiler.AsVar(&d); ok && v.Name() == "x" {
					reads = append(reads, snapshot{d.Pos() - v.Pos(), z})
				}
			})
			r, err := instructionCall(t, i, budget, "Run")
			if err != nil || r.Int() != 42 || !slices.Equal(reads, values) || len(got) == 0 {
				t.Fatal(r, err, got, reads)
			}
			if before == nil {
				before = got
			}
			if !slices.Equal(got, before) {
				t.Fatal("changed positions", before, got)
			}
		}
	}
}

type panicLocation struct{ file, site string }

func TestReplayLoadedLineDirective(t *testing.T) {
	checkLoadedPositions(t, "TestBytecodeLineDirective", "line", panicLocation{"directive.go", "original.go:100"})
}

func TestReplayLoadedSharedContextPositions(t *testing.T) {
	checkLoadedPositions(t, "TestBytecodeSharedContextPositions", "boom", panicLocation{"first.go", "first.go:3:7"}, panicLocation{"second.go", "second.go:3:7"})
}

// Load all programs before running any of them. ixgo shares its file set,
// while each ixgo2 program owns its own positions.
func checkLoadedPositions(t *testing.T, test, message string, files ...panicLocation) {
	t.Helper()
	mode := positionMode
	if len(files) > 1 {
		mode |= ixgo.SupportMultipleInterp
	}
	src := symbolSource(t, "bytecode_test.go", test)
	ctx := ixgo.NewContext(mode)
	fs := ctx.FileSet
	var want observedDelivery
	want.observeReference(ctx, nil)
	type program struct {
		ref    *ixgo.Interp
		vm     *x.Instance
		direct *x.Program
	}
	pairs := make([]program, len(files))
	for n, f := range files {
		wire, _ := exportSource(t, f.file, src, mode)
		ref, err := readProgram(wire, true)(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer ref.UnsafeRelease()
		p := positionProgram(t, f.file, src)
		i, err := cachedProgram(t, p).New()
		if err != nil {
			t.Fatal(err)
		}
		pairs[n] = program{ref, i, p}
	}
	if ctx.FileSet != fs {
		t.Fatal("file set replaced")
	}
	for n, pair := range pairs {
		want = observedDelivery{}
		_, err := pair.ref.RunFunc("Run")
		if err == nil || err.Error() != message || len(want.events) != 1 || want.events[0].pos != files[n].site {
			t.Fatal(files[n], err, want)
		}
		want.fault = err.Error()
		if direct := candidateDelivery(t, pair.direct, "Run", limit, nil, nil); !reflect.DeepEqual(direct, want) {
			t.Fatalf("%s source: %v want %v", files[n].file, direct, want)
		}
		for _, budget := range []int{limit, 1} {
			got := observeCandidate(t, pair.vm, "Run", budget, nil, nil)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s %d: %v want %v", files[n].file, budget, got, want)
			}
		}
	}
}

func replacementScripts(t *testing.T) (file string, sources []string) {
	t.Helper()
	body := fixtureBlock(t, "bytecode_test.go", "TestBytecodeReexportPreservesDescription")
	var prefix, suffix string
	for n := range ast.Preorder(body) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			continue
		}
		switch types.ExprString(call.Fun) {
		case "NewContext(mode).LoadInterp":
			file = fixtureString(t, call.Args[0])
			expr := call.Args[1].(*ast.BinaryExpr)
			prefix, suffix = fixtureString(t, expr.X.(*ast.BinaryExpr).X), fixtureString(t, expr.Y)
		case "compile":
			sources = append(sources, prefix+fixtureString(t, call.Args[0])+suffix)
		}
	}
	if file == "" || len(sources) != 2 {
		t.Fatal("missing replacement source", file, sources)
	}
	return
}

func TestReplayLoadedReexportPreservesDescription(t *testing.T) {
	file, src := replacementScripts(t)
	var refs, images [2][]byte
	for j, s := range src {
		refs[j], _ = exportSource(t, file, s, positionMode)
		wire, err := x.MarshalBytecode(positionProgram(t, file, s))
		if err != nil {
			t.Fatal(err)
		}
		images[j] = wire
	}
	// Reserve enough room to replace each input in place even when the
	// encoded lengths differ. Reset ixgo's public wrapper without copying locks.
	caller := func(pair [2][]byte) []byte { return slices.Grow(pair[0], max(0, len(pair[1])-len(pair[0]))) }
	a, b := caller(refs), caller(images)
	d, err := ixgo.ReadBytecode(bytes.NewReader(a), true)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := d.Load(ixgo.NewContext(positionMode))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	p, err := x.LoadBytecode(b)
	if err != nil {
		t.Fatal(err)
	}
	*d = ixgo.Bytecode{}
	copy(a[:cap(a)], refs[1])
	copy(b[:cap(b)], images[1])
	wire, _ := exportProgram(t, ref)
	loaded := cachedProgram(t, p)
	for _, budget := range []int{1, limit} {
		pair := loadedPair(t, wire, positionMode, loaded, budget)
		if got := pair.call("Run").Int(); got != 42 || got != pair.run("Run") {
			t.Fatal(got)
		}
	}
}
