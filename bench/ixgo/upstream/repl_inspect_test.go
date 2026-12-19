package upstream

import (
	"go/constant"
	"os"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/tools/go/ssa"
)

type replInspector interface {
	InspectSymbol(string) (ssa.Member, any, bool)
}

func checkReplSymbol(t *testing.T, ref replInspector, r *compiler.Repl, key string) {
	t.Helper()
	m, want, found := ref.InspectSymbol(key)
	s, v, ok := r.InspectSymbol(key)
	var decl x.Symbol
	if m != nil {
		decl = x.Symbol{Name: m.Name(), Kind: m.Token(), PackagePath: m.Package().Pkg.Path()}
	}
	if found != ok || s != decl {
		t.Fatalf("%s: %v %v %t vs %v %v %t", key, s, v, ok, m, want, found)
	}
	if current, exists := r.Program().GetSymbol(key); exists != (m != nil) || current != s {
		t.Fatal(key, current, s)
	}
	if !ok {
		if v != nil || want != nil {
			t.Fatal(key, v, want)
		}
		return
	}
	switch w := want.(type) {
	case *int:
		v, want = *v.(*int), *w
	case constant.Value:
		v, want = constant.Val(v.(constant.Value)), constant.Val(w)
	case reflect.Type:
		typ := v.(x.Type)
		if w.Kind() == reflect.Struct {
			v, _ = x.FieldType(typ, 0)
			want = w.Field(0).Type
		} else {
			v, want = typ.String(), w.String()
		}
	case func(int) int:
		want := w(21)
		if got := goFunc(t, v.(*x.Func)).(func(int) int)(21); got != want {
			t.Fatal(key, got, want)
		}
		for _, budget := range []int{1, limit} {
			got, err := invoke(v.(*x.Func), budget, x.Int(21))
			if err != nil || got.Int() != want {
				t.Fatal(key, got, err, want)
			}
		}
		return
	default:
		t.Fatalf("%s: unexpected result %T", key, w)
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatal(key, v, want)
	}
}

func TestReplayReplInspect(t *testing.T) {
	if _, ok := any(ixgo.NewRepl(ixgo.NewContext(0))).(replInspector); !ok {
		if os.Getenv("IXGO_SUITE") == "local" {
			t.Fatal("ixgo missing InspectSymbol")
		}
		t.Skip("this ixgo release predates REPL symbol inspection")
	}
	t.Run("TestReplKeepsImportedFunctionBindings", checkReplImportedBindings)
	for _, tc := range []struct {
		name, path, file string
		keys             []string
	}{
		{"TestReplCompilerSymbol", "", "", []string{"N"}},
		{inspectTest, "example.com/inspect", "inspect.go", []string{
			"Local", "example.com/inspect.Answer", "Number", "inspect.Number",
			"Double", "inspect.Double", "inspect.Host", "inspect.Counter", "inspect.Missing", "Identity",
		}},
		{"TestReplInspectGenericType", "example.com/boxes", "boxes.go", []string{"Box", "Alias", "boxes.Box", "IntBox"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := readRepl(t, tc.name)
			ctx := ixgo.NewContext(0)
			h := x.Bindings{}
			if tc.path != "" {
				if err := ctx.AddImportFile(tc.path, tc.file, fixture.source); err != nil {
					t.Fatal(err)
				}
				h[tc.path] = x.SourcePackage{tc.file: fixture.source}
			}
			host := tc.path + ".Host"
			if tc.name == inspectTest {
				ctx.RegisterExternal(host, inspectHost)
				h[host] = inspectHost
			}
			ref := ixgo.NewRepl(ctx)
			get := any(ref).(replInspector)
			r := compiler.NewRepl(h)
			r.Options.ExposeMethods = true
			if r.Program() != nil {
				t.Fatal("unexpected program before evaluation")
			}
			checkReplSymbol(t, get, r, tc.keys[0])
			eval := func(src string) {
				t.Helper()
				if _, _, err := ref.Eval(src); err != nil {
					t.Fatal(src, err)
				}
				if _, _, err := r.Eval(src); err != nil {
					t.Fatal(src, err)
				}
			}
			for _, src := range fixture.lines {
				eval(src)
			}
			for _, name := range tc.keys {
				checkReplSymbol(t, get, r, name)
			}
			if tc.name == inspectTest {
				ctx.RegisterExternal(host, nil)
				delete(h, host)
				checkReplSymbol(t, get, r, "inspect.Host")
			}
			if tc.name == "TestReplInspectGenericType" {
				if typ, ok := r.Program().Type("Box"); typ != nil || ok {
					t.Fatal("open generic has runtime type", typ)
				}
				if len(fixture.direct) != 1 {
					t.Fatal("missing IntBox expression")
				}
				eval(fixture.direct[0])
				checkReplSymbol(t, get, r, "n")
			}
		})
	}
}

// The original context_test.go fixture looks up the same imported
// function after each Eval. Also hold the first handle across the second.
func checkReplImportedBindings(t *testing.T) {
	const path = "example.com/repllib"
	f := readReplFile(t, "context_test.go", "TestReplKeepsImportedFunctionBindings")
	if f.source == "" || len(f.lines) != 2 {
		t.Fatal("invalid REPL import fixture", f)
	}
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	if err := ctx.AddImportFile(path, "lib.go", f.source); err != nil {
		t.Fatal(err)
	}
	ref := ixgo.NewRepl(ctx)
	inspector := any(ref).(replInspector)
	r := compiler.NewRepl(x.Bindings{path: x.SourcePackage{"lib.go": f.source}})
	var retained func(int) int
	for _, line := range f.lines {
		if _, _, err := ref.Eval(line); err != nil {
			t.Fatal(line, err)
		}
		if _, _, err := r.Eval(line); err != nil {
			t.Fatal(line, err)
		}
		_, value, ok := inspector.InspectSymbol("repllib.Add")
		add, typed := value.(func(int) int)
		if !ok || !typed {
			t.Fatal(line, value, ok)
		}
		fn, err := r.Instance().Bind("repllib.Add")
		if err != nil {
			t.Fatal(line, err)
		}
		current := goFunc(t, fn).(func(int) int)
		if retained == nil {
			retained = current
		}
		if want, got, prior := add(2), current(2), retained(2); want != 42 || got != want || prior != want {
			t.Fatal(line, want, got, prior)
		}
	}
}
