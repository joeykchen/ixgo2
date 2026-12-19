package upstream

import (
	"fmt"
	"log"
	"maps"
	"path"
	"reflect"
	"strings"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/crypto/hkdf"
	_ "github.com/goplus/ixgo/pkg/crypto/pbkdf2"
	_ "github.com/goplus/ixgo/pkg/crypto/sha256"
	_ "github.com/goplus/ixgo/pkg/github.com/goplus/ixgo/x/abi"
	_ "github.com/goplus/ixgo/pkg/runtime"
	_ "github.com/goplus/ixgo/pkg/weak"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compat/abi"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/crypto"
	"github.com/joeykchen/ixgo2/stdlib/sql"
)

func init() {
	logger := log.New(&referenceOutput, "", 0)
	ixgo.RegisterPackage(&ixgo.Package{Name: "log", Path: "log", Funcs: map[string]reflect.Value{
		"Print": reflect.ValueOf(logger.Print), "Println": reflect.ValueOf(logger.Println), "SetFlags": reflect.ValueOf(logger.SetFlags),
	}})
}

func sourceFiles(sources []string) ixgo2.SourcePackage {
	files := ixgo2.SourcePackage{}
	for i, src := range sources {
		files[fmt.Sprintf("part%d.go", i)] = src
	}
	return files
}

// Each script receives its own optional library bindings.
var patchBindings = map[string]func() ixgo2.Bindings{
	"crypto/hkdf":                  crypto.Bindings,
	"crypto/pbkdf2":                crypto.Bindings,
	"database/sql":                 sql.Bindings,
	"github.com/goplus/ixgo/x/abi": abi.Bindings,
}

func (f *replayFixture) loadPatches(s corpus.Script, report *corpus.Report, hosts ixgo2.Bindings) error {
	var packages []string
	switch s.Test {
	case "TestPatch":
		name := strings.TrimPrefix(path.Dir(s.Path), "test/patch/")
		if bind := patchBindings[name]; bind != nil {
			maps.Copy(hosts, bind())
			return nil
		}
		return bindTPLPatch(name, hosts)
	case "TestRegisterPatch", "TestPrebuildSSA":
		if s.Package == "fmt" {
			f.fmtPatch = true
			f.patches = append(f.patches, sourceImport{path: "fmt", src: s.Source})
			return nil
		}
		packages = []string{"fmt"}
		if s.Test == "TestPrebuildSSA" && s.Package == "main" {
			packages = append(packages, "log")
		}
	case "TestBytecodeGenericHostRoundTrip":
	default:
		return nil
	}
	for _, pkg := range packages {
		sources := scriptsFor(report, s.Path, s.Test, pkg)
		if len(sources) == 0 {
			return fmt.Errorf("%s: missing %s patches", s.Test, pkg)
		}
		hosts[pkg] = sourceFiles(sources)
		for _, src := range sources {
			f.patches = append(f.patches, sourceImport{path: pkg, src: src})
		}
	}
	if s.Test != "TestRegisterPatch" {
		logger := log.New(f.out, "", 0)
		hosts["log.Print"] = ixgo2.Procedure{Signature: reflect.TypeOf(logger.Print), Invoke: logger.Print}
		hosts["log.Println"] = ixgo2.Procedure{Signature: reflect.TypeOf(logger.Println), Invoke: logger.Println}
		hosts["log.SetFlags"] = logger.SetFlags
	}
	return nil
}
