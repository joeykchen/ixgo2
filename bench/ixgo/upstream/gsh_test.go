package upstream

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

const gshTests = "xgobuild/build_test.go"
const shellPath = "github.com/qiniu/x/gsh"

// Replay generated calls with a recording source package on both sides.
// Neither interpreter is given a shell, environment or process handles.
const recordingShell = `package gsh
import "fmt"
type App struct{}
func (*App) initApp(){}
func XGot_App_Main(a interface{initApp()}){a.(interface{ MainEntry() }).MainEntry()}
func (*App) XGo_Env(name string)string{return "<"+name+">"}
func (*App) XGo_Exec(name string,args ...string)error{fmt.Println("exec",name,args);return nil}
func (*App) Exec__0(env map[string]string,name string,args ...string)error{fmt.Println("env",env,name,args);return nil}
func (*App) Exec__1(line string)error{fmt.Println("line",line);return nil}
func (*App) Exec__2(name string,args ...string)error{fmt.Println("args",name,args);return nil}
`

func (f *replayFixture) shell(hosts ixgo2.Bindings) {
	hosts[shellPath] = ixgo2.SourcePackage{"shell.go": recordingShell}
	f.imports = append(f.imports, sourceImport{path: shellPath, file: "shell.go", src: recordingShell})
}

func (f *replayFixture) bindGsh(r *corpus.Report, hosts ixgo2.Bindings) error {
	switch f.test {
	case "patch_data", "TestGsh", "TestPackagePatchNoUse", "TestPackagePatch", "TestPackagePatchNormalize":
		f.shell(hosts)
	default:
		return nil
	}
	if f.test == "TestPackagePatch" || f.test == "TestPackagePatchNormalize" {
		patch := scriptsFor(r, gshTests, "patch_data", "gsh")
		if len(patch) != 1 {
			return fmt.Errorf("found %d patches", len(patch))
		}
		if f.test == "TestPackagePatchNormalize" {
			f.options.Patches = map[string]ixgo2.SourcePackage{shellPath: sourceFiles(patch)}
		} else {
			hosts[shellPath+"@patch"] = sourceFiles(patch)
		}
		f.patches = append(f.patches, sourceImport{path: shellPath, src: patch[0]})
	}
	return nil
}

// Import the real gsh type metadata into this test's private importer.
// Only the recording shell above is ever executable. The defining package
// of each patch declaration determines the path written by XGo.
func configureGsh(t *testing.T, cfg *xgofront.Config, test string, r *corpus.Report) {
	t.Helper()
	project := &modfile.Project{Class: "App", Ext: ".gsh", FullExt: "*.gsh", PkgPaths: []string{shellPath}}
	cfg.LookupClass = func(ext string) (*modfile.Project, bool) { return project, ext == project.Ext }
	if test == "TestGsh" {
		return
	}
	patch := scriptsFor(r, gshTests, "patch_data", "gsh")
	if len(patch) != 1 {
		t.Fatalf("found %d patches", len(patch))
	}
	path := shellPath + "@patch"
	if test == "TestPackagePatchNormalize" {
		path = shellPath
	}
	patchXGo(t, cfg, shellPath, path, patch[0])
}

// The original patch row exercises Point.Info directly. Use a separate
// caller to check the alias, generic instantiation and interface dispatch.
func TestReplayGshPatch(t *testing.T) {
	report := scanCorpus(t)
	src := scriptsFor(report, gshTests, "patch_data", "gsh")
	if len(src) != 1 {
		t.Fatalf("patches: %d", len(src))
	}
	var out bytes.Buffer
	hosts := ixgo2.PrintBindings(&out)
	f := replayFixture{out: &out, patches: []sourceImport{{path: shellPath, src: src[0]}}}
	f.shell(hosts)
	const probeSource = `package main
	import p "github.com/qiniu/x/gsh@patch"
	func Run(n int)int{
		pt:=&p.MyPoint{n,n+1}
		p.Dump(pt)
		p.Dump(p.Zero)
		p.XGot_App_XGox_GetWidget[int]("probe",p.Version)
		return pt.X+pt.Y
	}
	`
	hosts[shellPath+"@patch"] = sourceFiles(src)
	p, err := compiler.Compile("probe.go", probeSource, hosts)
	if err != nil {
		t.Fatal(err)
	}
	entry := probe{name: "Run", params: []string{"int"}, results: 1}
	c := call{Reference: entry.reference(probeSource, &f), Fast: entry.candidate(p, &out, limit, &f), Step: entry.candidate(p, &out, 1, &f)}
	if classify(c) != "match" || len(c.Reference.Values) != 4 || c.Reference.Print == "" {
		t.Fatalf("patch calls: %+v", c)
	}
}
