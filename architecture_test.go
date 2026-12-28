//go:build !wasm

package ixgo2_test

import (
	"bytes"
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const root = "github.com/joeykchen/ixgo2"

// Runtime handles are aliases of internal types. An exported field would
// let callers mutate a shared execution plan or a live register window.
func TestRuntimeHandles(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[ixgo2.Program](), reflect.TypeFor[ixgo2.Instance](),
		reflect.TypeFor[ixgo2.Func](), reflect.TypeFor[ixgo2.Value](),
	} {
		for _, field := range reflect.VisibleFields(typ) {
			if !field.IsExported() {
				continue
			}
			if typ == reflect.TypeFor[ixgo2.Func]() && (field.Name == "Budget" || field.Name == "KeepWorkers" || field.Name == "PropagateHostPanics") {
				continue
			}
			t.Errorf("unexpected public field %s.%s", typ, field.Name)
		}
	}
}

func targetEnv(target string) []string {
	env := append(os.Environ(), "GOWORK=off")
	if target == "js/wasm" {
		env = append(env, "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOMAXPROCS=1")
	}
	return env
}

func listPackages(t *testing.T, env []string, tags string, args ...string) string {
	t.Helper()
	args = append([]string{"list", "-mod=readonly", "-tags=" + tags}, args...)
	cmd := exec.Command("go", args...)
	cmd.Env, cmd.Stderr = env, os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// Check transitive production imports without inheriting build tags from
// GOFLAGS. The runtime import alone must keep the compiler out of the graph.
func TestPackageBoundaries(t *testing.T) {
	for _, target := range []string{"native", "js/wasm"} {
		t.Run(target, func(t *testing.T) {
			out := listPackages(t, targetEnv(target), "", "-f", `{{.ImportPath}} {{join .Deps " "}}`,
				".", "./compiler", "./runtime/...", "./internal/...", "./xgofront", "./xgo", "./xgo/dynamic",
				"./stdlib/...", "./cmd/...", "./examples/...")
			for line := range strings.Lines(out) {
				fields := strings.Fields(line)
				for _, dep := range fields[1:] {
					if !allowedDependency(fields[0], dep) {
						t.Errorf("%s depends on %s", fields[0], dep)
						break
					}
				}
			}
		})
	}
}

func allowedDependency(pkg, dep string) bool {
	if dep == "reflect" && (pkg == root+"/internal/vm" || pkg == root+"/internal/engine/storage") {
		return false
	}
	if importsPath(dep, root+"/framework", "github.com/goplus/spx", "github.com/goplus/ixgo") {
		return false
	}
	if !importsPath(pkg, root+"/examples") && importsPath(dep, root+"/examples") {
		return false
	}
	if importsPath(pkg, root+"/stdlib") {
		return runtimeDependency(dep) || importsPath(dep, root+"/stdlib", "github.com/qiniu/x")
	}
	first, _, _ := strings.Cut(dep, "/")
	std := !strings.Contains(first, ".")
	switch pkg {
	case root + "/cmd/ixgo2run":
		return dep == root+"/cmd/internal/cli" || runtimeDependency(dep)
	case root + "/cmd/internal/cli", root + "/internal/inspect", root + "/runtime", root + "/runtime/bundle", root + "/internal/engine/image", root + "/xgo/dynamic":
		return runtimeDependency(dep)
	case root + "/internal/engine":
		// The image codec depends on the engine's snapshot, never the reverse.
		return runtimeDependency(dep) && dep != root+"/internal/engine/image"
	case root + "/internal/engine/trace":
		return dep == "go/token" || dep == "github.com/visualfc/gid" || std && first != "go"
	case root + "/internal/engine/libcall":
		return dep == root+"/internal/engine/storage" || dep == root+"/internal/vm" || std && first != "go"
	case root + "/internal/memo", root + "/internal/engine/plan", root + "/internal/engine/storage":
		return dep == root+"/internal/vm" || std && first != "go"
	case root:
		return false // Documentation only.
	case root + "/compiler":
		// Compiling in-memory sources does not require file selection or go.mod parsing.
		return dep != "go/build" && !importsPath(dep, root+"/internal/sourcefs", "golang.org/x/mod/modfile",
			root+"/xgofront", root+"/xgo", root+"/internal/ixgotest", root+"/typegraph",
			"github.com/goplus/xgo", "github.com/goplus/gogen")
	case root + "/internal/gofront":
		return !importsPath(dep, root) || dep == root+"/internal/typecheck"
	case root + "/internal/host":
		return std
	case root + "/internal/bytecode":
		// File layout must be independent of the compiler and VM.
		return std && dep != "go/types"
	case root + "/internal/vm", root + "/internal/reflectx", root + "/internal/regalloc":
		return std && first != "go"
	case root + "/xgofront":
		return dep != root && !importsPath(dep, root+"/internal/vm", root+"/xgo", root+"/runtime", root+"/compiler")
	}
	return true
}

func importsPath(pkg string, paths ...string) bool {
	for _, path := range paths {
		if pkg == path || strings.HasPrefix(pkg, path+"/") {
			return true
		}
	}
	return false
}

// The compiler and a separate bytecode runtime must agree on the
// image format, register layouts, native queries and closure captures.
func TestBytecodeRuntime(t *testing.T) {
	p, err := compiler.Compile("offline.go", `package main
import "reflect"
import "os"
import "io"
import "fmt"
func Run() int {
    if _,err:=fmt.Fprintln(os.Stderr,"ready");err!=nil {return 0}
    if _,err:=io.Copy(os.Stdout,os.Stdin);err!=nil {return 0}
    if len(os.Args) != 2 || os.Args[1] != "-arg" {return 0}
    v := reflect.ValueOf(41)
    read := func() int { return int(v.Int()) }
    typ := reflect.TypeOf(read)
    f := reflect.MakeFunc(typ, func([]reflect.Value) []reflect.Value {
        return []reflect.Value{reflect.ValueOf(read())}
    })
    return f.Interface().(func() int)()+typ.NumOut()
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ixgo2.MarshalEntryPoints(p, "Run")
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "app.ixb")
	if err := os.WriteFile(image, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"native", "js/wasm"} {
		env := targetEnv(target)
		for _, tags := range []string{"", "ixgo2_noreflect", "ixgo2_nomemo", "ixgo2_noreflect,ixgo2_nomemo"} {
			t.Run(target+"/"+cmp.Or(tags, "default"), func(t *testing.T) {
				checkRuntimeImports(t, env, tags)
				binary := filepath.Join(t.TempDir(), "ixgo2run.exe")
				build := exec.Command("go", "build", "-tags="+tags, "-o", binary, "./cmd/ixgo2run")
				build.Env = env
				if out, err := build.CombinedOutput(); err != nil {
					t.Fatalf("build: %v\n%s", err, out)
				}
				checkRuntimeSymbols(t, binary, tags)
				args := []string{binary, "-func", "Run", image, "--", "-arg"}
				if target == "js/wasm" {
					if _, err := exec.LookPath("node"); err != nil {
						t.Skip("Node unavailable, checked Wasm dependencies and symbols only")
					}
					// Match the Go launcher without requiring Bash or an executable script.
					runner := filepath.Join(runtime.GOROOT(), "lib", "wasm", "wasm_exec_node.js")
					args = append([]string{"node", "--stack-size=8192", runner}, args...)
				}
				cmd := exec.Command(args[0], args[1:]...)
				cmd.Env = env
				var out, diag strings.Builder
				cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("input/"), &out, &diag
				if err := cmd.Run(); err != nil || out.String() != "input/42\n" || diag.String() != "ready\n" {
					t.Errorf("bytecode runtime: %v, stdout %q, stderr %q", err, out.String(), diag.String())
				}
			})
		}
	}
}

// The engine and its public entry points share a small dependency set.
// go/token and go/constant carry source positions and exported constants.
func runtimeDependency(dep string) bool {
	switch dep {
	case "go/token", "go/constant", "github.com/visualfc/gid",
		root + "/runtime", root + "/runtime/exactconst", root + "/runtime/scriptreflect",
		root + "/internal/engine", root + "/internal/bytecode",
		root + "/internal/engine/image", root + "/internal/engine/trace",
		root + "/internal/engine/libcall", root + "/internal/engine/plan", root + "/internal/engine/storage",
		root + "/internal/host", root + "/internal/memo", root + "/internal/reflectx",
		root + "/internal/vm":
		return true
	}
	first, _, _ := strings.Cut(dep, "/")
	return first != "go" && !strings.Contains(first, ".")
}

func checkRuntimeImports(t *testing.T, env []string, tags string) {
	t.Helper()
	out := listPackages(t, env, tags, "-deps", "-f", `{{if .DepOnly}}{{.ImportPath}} {{join .Imports " "}}{{end}}`, "./cmd/ixgo2run")
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		dep := fields[0]
		if dep == root+"/internal/memo" && strings.Contains(tags, "ixgo2_nomemo") {
			t.Errorf("bytecode runtime imports %s", dep)
		}
		if dep == root+"/internal/bytecode" && slices.Contains(fields[1:], "reflect") {
			t.Error("image reader imports reflect")
		}
		if !allowedDependency(root+"/cmd/ixgo2run", dep) {
			t.Errorf("bytecode runtime imports %s", dep)
		}
	}
}

// Go's nm cannot inspect Wasm. Check Go's function names in the actual
// executable on both targets, using the decoder as a positive control.
func checkRuntimeSymbols(t *testing.T, binary, tags string) {
	t.Helper()
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tags, "ixgo2_noreflect") {
		// The script query key reflect.MakeFunc remains in the registry.
		// Only Go's native implementation needs the callReflect trampoline.
		for _, symbol := range []string{"reflect.(*rtype).MethodByName", "reflect.Value.Call", "reflect.Value.call", "reflect.callReflect"} {
			if bytes.Contains(data, []byte(symbol)) {
				t.Errorf("trimmed runtime retains %s", symbol)
			}
		}
	}
	const prefix = root + "/internal/engine/image."
	if !bytes.Contains(data, []byte(prefix+"decodeProgram")) {
		t.Fatal("missing program decoder symbol")
	}
	if bytes.Contains(data, []byte(prefix+"encodeProgram")) || bytes.Contains(data, []byte(root+"/internal/bytecode.(*Writer).")) {
		t.Error("bytecode runtime links the image writer")
	}
}
