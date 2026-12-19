package upstream

import (
	"go/token"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/typegraph"
)

const runtimeNamesTest = "TestBytecodeInvalidRuntimeNames"
const wantRuntimeValue = `(string:"main", string:"Value", bool:true, int:1, string:"N", string:"int", int64:42)`
const runtimeCheck = `
import "reflect"
func Check() (string, string, bool, int, string, string, int64) {
 v := reflect.ValueOf(Run())
 t := v.Type()
 f := t.Field(0)
 return t.PkgPath(), t.Name(), t.Kind()==reflect.Struct, t.NumField(), f.Name, f.Type.String(), v.Field(0).Int()
}
`

func runtimeValue(i *ixgo.Interp) ([]any, error) {
	x, err := i.RunFunc("Run")
	if err != nil {
		return nil, err
	}
	return runtimeFields(x), nil
}
func runtimeFields(x any) []any {
	v := reflect.ValueOf(x)
	t := v.Type()
	f := t.Field(0)
	return []any{t.PkgPath(), t.Name(), t.Kind() == reflect.Struct, t.NumField(), f.Name, f.Type.String(), v.Field(0).Int()}
}

func TestReplayRuntimeNames(t *testing.T) {
	report := scanCorpus(t)
	s := mainScript(t, report, "bytecode_test.go", runtimeNamesTest)
	r := replay(s, report)
	checkSingleCall(t, r, "Run", []string{"main.Value:main.Value{N:42}"})
	// Compare the script's reflected fields with an actual native any result.
	f := bindPointerCheck(t, "names.go", s.Source, runtimeCheck)
	opt := compiler.Options{StructType: reflectx.NamedTypeOf}
	p, err := opt.CompileFiles(map[string]string{"names.go": s.Source}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		v, err := invoke(f, budget)
		if err != nil || typedValue(v.Interface(), 7) != wantRuntimeValue {
			t.Fatal(v, err)
		}
		host, err := instructionCall(t, i, budget, "Run")
		if err != nil || !reflect.DeepEqual(runtimeFields(host.Interface()), v.Interface()) {
			t.Fatal(host, err)
		}
	}
}

// The reference mutates a private runtime-name table. Check missing links
// and duplicate declarations in the public type graph, and qualified names
// against the program compiled from the same original source.
func TestReplayRuntimeDeclarations(t *testing.T) {
	src := symbolSource(t, "bytecode_test.go", runtimeNamesTest)
	const file = "names.go"
	pkg, err := ixgo.NewContext(bytecodeCheckMode).LoadFile(file, src)
	if err != nil {
		t.Fatal(err)
	}
	table, err := typegraph.Encode(pkg.Pkg.Scope().Lookup("Value").Type())
	if err != nil {
		t.Fatal(err)
	}
	types, err := table.Decode()
	if err != nil || len(types) != 1 || types[0].String() != "main.Value" {
		t.Fatal(types, err)
	}
	id := table.Roots[0] - 1
	original := table.Nodes[id]
	table.Nodes[id].Elem = 0
	if _, err := table.Decode(); err == nil {
		t.Fatal("accepted missing declaration")
	}
	table.Nodes[id] = original
	table.Nodes = append(table.Nodes, original)
	if _, err := table.Decode(); err == nil {
		t.Fatal("accepted duplicate declaration")
	}
	p := symbolProgram(t, file, src)
	valid := types[0].String()
	for _, name := range []string{valid, "other.Value", "main.Other"} {
		typ, found := p.Type(name)
		sym, declared := p.GetSymbol(name)
		if found != (name == valid) || declared != found {
			t.Fatal(name, typ, sym)
		}
		if found && (sym.Kind != token.TYPE || typ.Name() != sym.Name || typ.PkgPath() != sym.PackagePath || typ.String() != name) {
			t.Fatal(name, typ, sym)
		}
	}
}
