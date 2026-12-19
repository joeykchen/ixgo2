package upstream

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The local reference suite runs TestScopedExit itself. Replay the same
// host counts here without importing testdata absent from the pinned release.
func TestReplayScopeBindings(t *testing.T) {
	sources := scriptsFor(scanCorpus(t), "scoped_exit_test.go", "TestScopedExit", "main")
	if len(sources) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		t.Skip("scoped exit fixture unavailable")
	}
	if len(sources) != 1 {
		t.Fatal("scoped exit fixtures", len(sources))
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata/scopedexit/host.go"))
	if err != nil {
		t.Fatal(err)
	}
	const path = dataPath + "scopedexit"
	type stopped struct{}
	var calls int
	wrapper := func(count *int) func(func()) {
		return func(cb func()) {
			*count++
			defer func() {
				if v := recover(); v != nil && v != (stopped{}) {
					panic(v)
				}
			}()
			cb()
		}
	}
	contract := x.ScopedExit{Scope: path + ".Scope", Exit: path + ".(*Receiver).Exit", Code: -1, Invoke: wrapper(&calls), Method: func(m x.MethodCall) x.Value {
		if m.Arg(0).Int() == -1 {
			panic(stopped{})
		}
		return x.Value{}
	}}
	for _, mode := range []string{"normal", "disabled", "hook", "override", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			hosts := x.Bindings{path: x.SourcePackage{"host.go": string(data)}}
			opt := compiler.Options{ScopedExits: []x.ScopedExit{contract}}
			count := &calls
			want := 5
			switch mode {
			case "normal":
				want = 2
			case "disabled":
				opt.ScopedExits = nil
				hosts[contract.Scope], hosts[contract.Exit] = contract.Invoke, contract.Method
			case "override":
				hosts[contract.Scope] = contract.Invoke
			case "replacement":
				count = new(int)
				hosts[contract.Scope] = wrapper(count)
			}
			p, err := opt.CompileFiles(map[string]string{"main.go": sources[0]}, hosts)
			if err != nil {
				t.Fatal(err)
			}
			blob, err := x.MarshalBytecode(p)
			if err != nil {
				t.Fatal(err)
			}
			q, err := opt.LoadBytecode(blob, hosts)
			if err != nil {
				t.Fatal(err)
			}
			for _, program := range []*x.Program{p, q} {
				for _, budget := range []int{limit, 1} {
					*count = 0
					i := matrixInstance(t, program)
					if mode == "hook" {
						i.SetFuncHook(func(x.DebugInfo) {}, nil)
					}
					if v, err := instructionCall(t, i, budget, "Run"); err != nil || v.Int() != 2 || *count != want {
						t.Fatalf("Run=%v err=%v calls=%d, want 2,nil,%d", v, err, *count, want)
					}
					if _, err := instructionCall(t, i, budget, "Nil"); err == nil || *count != want+1 {
						t.Fatalf("Nil err=%v calls=%d, want panic and %d calls", err, *count, want+1)
					}
				}
			}
		})
	}
}
