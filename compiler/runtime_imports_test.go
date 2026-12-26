package compiler

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

func TestRuntimeImportPlans(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		trace     bool
	}{
		{"target", `import "runtime"; const _ = runtime.GOOS`, false},
		{"alias", `import rt "runtime"; const _ = rt.GOARCH
			func f(){rt:=struct{ Stack int }{}; _=rt.Stack}`, false},
		{"dot", `import . "runtime"; const _ = GOOS + GOARCH`, false},
		{"blank", `import _ "runtime"`, true},
		{"function", `import . "runtime"; const _ = GOOS; var f = Caller`, true},
		{"gc", `import rt "runtime"; const _ = rt.GOOS; func f(){rt.GC()}`, true},
		{"weak", `import ("runtime"; _ "weak"); const _ = runtime.GOARCH`, true},
		{"reflect", `import ("runtime"; "reflect"); var v = reflect.ValueOf(runtime.GOOS)`, true},
		{"debug", `import ("runtime"; "runtime/debug"); const _ = runtime.GOOS; func f(){debug.Stack()}`, true},
		{"linkname", `import ("runtime"; _ "unsafe")
			const _ = runtime.GOOS
			//go:linkname stack runtime.Stack
			func stack([]byte,bool) int`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range programVariants(t, "package main\n"+tc.src+"\nfunc sq(i int) int { return i*i }") {
				plan := namedPlan(t, p.ExplainPlan(), "main.sq")
				if tc.trace && plan.LeafReason != "tracing enabled" || !tc.trace && plan.FastPath != "leaf" {
					t.Fatalf("want tracing=%v, got %+v", tc.trace, plan)
				}
			}
		})
	}
}

func TestRuntimeImportInPatch(t *testing.T) {
	hosts := runtime.Bindings{"lib": runtime.SourcePackage{"lib.go": `package lib
		import "runtime"
		const OS = runtime.GOOS`}}
	opt := Options{Patches: map[string]runtime.SourcePackage{"lib": {"patch.go": `package lib
		import rt "runtime"
		func Name() string {
			pc,_,_,_:=rt.Caller(1)
			return rt.FuncForPC(pc).Name()
		}`}}}
	p, err := opt.CompileFiles(map[string]string{"main.go": `package main
		import ("lib"; "runtime")
		const _ = runtime.GOARCH
		func run() bool { return lib.Name()=="main.run" }`}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*engine.Program{p, relinkHostProgram(t, p, nil)} {
		if !engine.CodeOf(p).Tracing {
			t.Fatal("lost tracing requested by a dependency patch")
		}
		if got, err := bindProgram(t, p)("run").Call(); err != nil || !got.Bool() {
			t.Fatal(got, err)
		}
	}
}

func TestRuntimeInitImports(t *testing.T) {
	opt := Options{}.WithInitImports(map[string][]string{"": {"runtime"}})
	for _, p := range compileAndReload(t, opt, "package main") {
		if !engine.CodeOf(p).Tracing {
			t.Fatal("lost tracing for initialization import")
		}
	}
	opt = Options{}.WithInitImports(map[string][]string{"unused": {"runtime"}})
	for _, p := range compileAndReload(t, opt, `package main; import "runtime"; const _=runtime.GOOS`) {
		if engine.CodeOf(p).Tracing {
			t.Fatal("unreachable importer enabled tracing")
		}
	}
}

func TestRuntimeReplImports(t *testing.T) {
	r := NewRepl(nil)
	for _, src := range []string{`import rt "runtime"`, `rt.GOOS`, `rt.Caller(0)`} {
		if _, _, err := r.Eval(src); err != nil {
			t.Fatal(err)
		}
		if !engine.CodeOf(r.Program()).Tracing {
			t.Fatalf("lost REPL tracing after %s", src)
		}
	}
}

const runtimeSquares = `package main
import "runtime"
const _ = runtime.GOOS
func sq(i int) int { return i*i }
func Frame(n int) int {
	sum:=0
	for i:=0;i<n;i++ { sum+=sq(i) }
	return sum
}`

func TestRuntimeConstantObservers(t *testing.T) {
	for _, p := range programVariants(t, runtimeSquares+`
		func fail() { panic(Frame(3)) }
		func run() { fail() }`) {
		f := bindProgram(t, p)("run")
		i := engine.State(f).Instance
		seen := false
		i.SetDebug(func(d engine.DebugInfo) { seen = seen || d.Function == "sq" })
		var stack []string
		i.SetUnhandledPanic(func(e engine.PanicError) {
			for d := range e.Frames() {
				stack = append(stack, d.Function)
			}
		})
		if _, err := f.Call(); err == nil || !seen || !slices.Equal(stack, []string{"fail", "run"}) {
			t.Fatal(err, seen, stack)
		}
	}
}

func TestRuntimeConstantMemoization(t *testing.T) {
	for _, p := range statePrograms(t, "import \"runtime\"\nconst _ = runtime.GOARCH\n"+splitScript) {
		if compiledFunc(p, "split").Memo != engine.MemoEnabled {
			t.Fatal("constant-only import changed memoization")
		}
	}
}

func BenchmarkRuntimeConstantLoop(b *testing.B) {
	_, f := blockInstance(b, runtimeSquares)
	b.ReportAllocs()
	for b.Loop() {
		if v, err := f.Call(engine.Int(1024)); err != nil || v.Int() != 1023*1024*2047/6 {
			b.Fatal(v, err)
		}
	}
}
