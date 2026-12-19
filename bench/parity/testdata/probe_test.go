package baseline

import (
	"encoding/json"
	"fmt"
	"go/types"
	"math"
	"os"
	"reflect"
	"testing"

	"bridge"
	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/xgobuild" // Enable .xgo parsing in ixgo.Context.ParseFile.
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

var bridges = map[string]any{
	"Add": bridge.Add, "Add3": bridge.Add3, "Pair": bridge.Pair, "Read": bridge.Read,
	"Apply": bridge.Apply, "Variadic": bridge.Variadic, "Lookup": bridge.Lookup,
}

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Path: "fmt", Name: "fmt", Funcs: map[string]reflect.Value{
		"Print": reflect.ValueOf(fmt.Print), "Println": reflect.ValueOf(fmt.Println),
	}})
	functions := map[string]reflect.Value{}
	for name, fn := range bridges {
		functions[name] = reflect.ValueOf(fn)
	}
	ixgo.RegisterPackage(&ixgo.Package{Path: "bridge", Name: "bridge", Funcs: functions})
}

type probe struct {
	Name, Title                   string
	IX, IXRawXGo, IXAfterXGo      observation
	IX2, GoLoaded, XGo, XGoLoaded observation
}

// Exercise a fresh instance and the exact same code after serialization.
// A frontend rejection has no bytecode to reload.
func observePair(files sources, host xgo.Host, compile func(sources) (*ixgo2.Program, error)) (fresh, loaded observation) {
	var program *ixgo2.Program
	fresh = observe(files, func(src sources, o *observation) error {
		var err error
		program, err = compile(src)
		return runProgram(program, err, o)
	})
	if fresh.Phase != "done" {
		return fresh, observation{Phase: "skipped"}
	}
	loaded = observe(nil, func(_ sources, o *observation) error {
		o.Phase = "marshal"
		data, err := ixgo2.MarshalBytecode(program)
		if err != nil {
			return err
		}
		o.Phase = "load"
		p, err := host.LoadBytecode(data)
		return runProgram(p, err, o)
	})
	return fresh, loaded
}

// Give both XGo paths the same API declarations, derived from the native
// functions. Both ixgo2 entry points link the same bridge bindings.
func sampleHost(t *testing.T) xgo.Host {
	t.Helper()
	imports := xgofront.Packages{}
	for path, functions := range map[string]ixgo2.Bindings{
		"bridge": bridges,
		"math":   {"Abs": math.Abs, "Mod": math.Mod},
	} {
		pkg := types.NewPackage(path, path)
		sigs, err := compiler.FuncSignatures(functions)
		if err != nil {
			t.Fatal(err)
		}
		for name, sig := range sigs {
			pkg.Scope().Insert(types.NewFunc(0, pkg, name, sig))
		}
		pkg.MarkComplete()
		imports[path] = pkg
	}
	bindings := ixgo2.Bindings{}
	for name, fn := range bridges {
		bindings["bridge."+name] = fn
	}
	return xgo.Host{Frontend: xgofront.Config{Importer: imports}, Bindings: bindings}
}

func xgoInput(files sources) map[string][]byte {
	return map[string][]byte{"main.xgo": []byte(files["main.xgo"])}
}

// All corpus inputs are also valid Go. Guard against silently testing the Go
// parser twice if ixgo's XGo registration changes.
func TestXGoEntry(t *testing.T) {
	const src = "package main\nfunc Frame(n int) int { return [n,n][0] }"
	if goOnly := observe(sources{"main.go": src}, runIXGo); goOnly.Phase != "compile" {
		t.Fatalf("expected a Go syntax error, got %+v", goOnly)
	}
	got := observe(sources{"main.xgo": src}, runIXGo)
	if got.Phase != "done" || !reflect.DeepEqual(got.Values, []any{0, 1, 5, 2}) {
		t.Fatalf("ixgo XGo entry unavailable: %+v", got)
	}
}

func TestDiffSamples(t *testing.T) {
	var samples [][3]string
	raw, err := os.ReadFile(os.Getenv("CASES"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &samples); err != nil {
		t.Fatal(err)
	}
	host := sampleHost(t)
	var rows []probe
	for _, s := range samples {
		files := single(s[2])
		row := probe{Name: s[0], Title: s[1]}
		t.Log("case", s[0])
		row.IX = observe(files, runIXGo)
		row.IX2, row.GoLoaded = observePair(files, host, func(files sources) (*ixgo2.Program, error) {
			return compiler.CompileFiles(files, host.Bindings)
		})
		xfiles := sources{"main.xgo": files["main.go"]}
		row.IXRawXGo = observe(xfiles, runIXGo)
		row.XGo, row.XGoLoaded = observePair(xfiles, host, func(files sources) (*ixgo2.Program, error) {
			return host.Compile(xgoInput(files))
		})
		// Keep the rendered-source comparison separate from ixgo's own frontend.
		lowered, err := host.Frontend.Generate(xgoInput(xfiles))
		if err != nil {
			row.IXAfterXGo = observation{Phase: "front", Error: err.Error()}
		} else {
			row.IXAfterXGo = observe(sources{"main.go": string(lowered)}, runIXGo)
		}
		rows = append(rows, row)
	}
	buf, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(os.Getenv("REPORT"), buf, 0644); err != nil {
		t.Fatal(err)
	}
}
