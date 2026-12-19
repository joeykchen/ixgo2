package upstream

import (
	"bytes"
	"encoding/gob"
	"encoding/json"

	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/typegraph"
)

func wirePackage(t *testing.T, path, test string) *types.Package {
	t.Helper()
	sources := scriptsFor(scanCorpus(t), path, test, "wire")
	if len(sources) != 1 {
		t.Fatalf("%s has %d sources", test, len(sources))
	}
	fs := token.NewFileSet()
	f, e := parser.ParseFile(fs, "wire.go", sources[0], parser.SkipObjectResolution)
	if e != nil {
		t.Fatal(e)
	}
	p, e := new(types.Config).Check("test/wire", fs, []*ast.File{f}, nil)
	if e != nil {
		t.Fatal(e)
	}
	return p
}

func roundTripTypes(t *testing.T, ts []types.Type, check func(*testing.T, []types.Type)) {
	t.Helper()
	table, e := typegraph.Encode(ts...)
	if e != nil {
		t.Fatal(e)
	}
	for _, format := range []string{"gob", "json"} {
		t.Run(format, func(t *testing.T) {
			var data bytes.Buffer
			var decoded typegraph.Table
			var enc interface{ Encode(any) error } = gob.NewEncoder(&data)
			var dec interface{ Decode(any) error } = gob.NewDecoder(&data)
			if format == "json" {
				enc, dec = json.NewEncoder(&data), json.NewDecoder(&data)
			}
			if e := enc.Encode(table); e != nil {
				t.Fatal(e)
			}
			if e := dec.Decode(&decoded); e != nil {
				t.Fatal(e)
			}
			got, e := decoded.Decode()
			if e != nil {
				t.Fatal(e)
			}
			check(t, got)
		})
	}
}

func TestReplayTypeGraph(t *testing.T) {
	p := wirePackage(t, "bytecode_test.go", "TestBytecodeTypesRoundTrip")
	names := []string{"Node", "Other", "I", "J", "Alias", "B", "S", "F", "Left", "Right", "Recursive"}
	var ts []types.Type
	for _, name := range names {
		ts = append(ts, p.Scope().Lookup(name).Type())
	}
	roundTripTypes(t, append(ts, nil), func(t *testing.T, got []types.Type) {
		byName := map[string]types.Type{}
		for j, name := range names {
			byName[name] = got[j]
		}
		if got[len(names)] != nil || byName["Alias"] != byName["Node"] {
			t.Fatal("nil or alias identity")
		}
		node := byName["Node"].(*types.Named)
		pkg := node.Obj().Pkg()
		fields := node.Underlying().(*types.Struct)
		if node == ts[0] || pkg == p || fields.Field(0).Type().(*types.Pointer).Elem() != node || pkg.Scope().Lookup("Node").Type() != node {
			t.Fatal("recursive identity")
		}
		if fields.Tag(1) != `json:"hidden"` || fields.Field(1).Pkg() != pkg || fields.Field(3).Type().(*types.Chan).Dir() != types.SendOnly || fields.Field(4).Type().(*types.Array).Len() != 3 {
			t.Fatal(fields)
		}
		sig := node.Method(0).Signature()
		if sig.Recv().Type().(*types.Pointer).Elem() != node || !sig.Variadic() || sig.Params().At(1).Name() != "rest" || sig.Results().At(0).Name() != "out" {
			t.Fatal(sig)
		}
		if byName["J"].Underlying().(*types.Interface).NumMethods() != 2 || types.NewMethodSet(byName["Other"]).Len() != 1 {
			t.Fatal("promoted methods")
		}
		for _, pair := range [][2]string{{"Left", "Right"}, {"Right", "Left"}} {
			if byName[pair[0]].Underlying().(*types.Struct).Field(0).Type().(*types.Pointer).Elem() != byName[pair[1]] {
				t.Fatal(pair)
			}
		}
		rec := byName["Recursive"]
		if rec.Underlying().(*types.Interface).Method(0).Signature().Results().At(0).Type() != rec {
			t.Fatal(rec)
		}
		b := byName["B"].(*types.Named)
		if b == byName["S"] || b.Obj().Name() != "Box[int]" || b.Method(0).Signature().Results().At(0).Type() != types.Typ[types.Int] {
			t.Fatal(b)
		}
	})
}

func TestReplayGraphMethodBinding(t *testing.T) {
	p, pkg, ref := lookupSource(t)
	roundTripTypes(t, []types.Type{pkg.Scope().Lookup("Wrapped").Type()}, func(t *testing.T, got []types.Type) {
		restored := got[0].(*types.Named).Obj().Pkg()
		// The reference resolves against its loaded package. ixgo2 receives
		// an independent declaration decoded from the saved table.
		for _, m := range receiverInputs[lookupTest] {
			query := m.selection(restored)
			c := call{Name: m.name, Reference: m.reference(ref, m.selection(pkg)),
				Fast: m.candidate(p, query, limit), Step: m.candidate(p, query, 1)}
			if classify(c) != "match" || !slices.Equal(c.Reference.Values, []string{"int:42"}) {
				t.Fatalf("%+v", c)
			}
		}
	})
}

// Assert the public effects independently of the two interpreters. In
// particular, two shadowed local types must stay distinct even when their
// names, fields and generic argument shapes are identical.
func TestReplayWireValues(t *testing.T) {
	report := scanCorpus(t)
	want := map[string][]any{
		"TestBytecodeTypesRoundTrip":          {true, true, true, 42, "text"},
		"TestTypeGraphIdentity":               {true, false, 42, "text"},
		"TestBytecodeGenericInstanceIdentity": {true, false, "text"},
		"TestBytecodeLocalGenericInstance":    {42, false},
		"TestTypeHasLocalScope":               {false, true},
	}
	for _, s := range report.Scripts {
		vals, ok := want[s.Test]
		if !ok || s.Package != "wire" {
			continue
		}
		r := replay(s, report)
		expected := []string{typedValue(vals, len(vals))}
		if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Name != "Probe[host]" || !slices.Equal(r.Calls[0].Reference.Values, expected) {
			t.Errorf("%s: want %v, got %+v", s.Test, expected, r)
		}
		delete(want, s.Test)
	}
	for missing := range want {
		t.Errorf("missing %s", missing)
	}
}
