package upstream

import (
	"bytes"
	"fmt"
	"iter"
	"os"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const directPackage = "ixgo.test/direct_call"
const directKey = directPackage + ".Add"

func add(x, y int) int      { return x + y }
func selector(int, int) int { return -1 } // The upstream selector deliberately replaces Add.

var directOps = map[string]func(int, int) int{
	"TestStaticPackageCallUsesDirectCall":        add,
	"TestContextOverrideSkipsStaticDirectCall":   func(x, y int) int { return x + y + 1 },
	"TestStaticDirectCallUsesRegisteredSelector": selector,
}

// Replay is serial. ixgo registers selectors process-wide, so use one stable
// dispatcher and scope the selected callback to a single reference execution.
var activeDirect = add
var referenceBuiltins builtinCalls

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Name: "directcall", Path: directPackage, Funcs: map[string]reflect.Value{"Add": reflect.ValueOf(add)}})
	ixgo.RegisterDirectCalls(directPackage, map[string]ixgo.DirectCallAdapter{
		"Add": func(c ixgo.DirectCallContext) {
			c.SetResult(activeDirect(ixgo.DirectCallArg[int](c, 0), ixgo.DirectCallArg[int](c, 1)))
		},
	})
	ixgo.RegisterCustomBuiltin("typeof", reflect.TypeOf)
	ixgo.RegisterCustomBuiltin("dump_info", referenceBuiltins.info)
	ixgo.RegisterCustomBuiltin("dump_ints", referenceBuiltins.ints)
}

func installDirect(ctx *ixgo.Context, test string, fn func(int, int) int) func() {
	old := activeDirect
	if test == "TestContextOverrideSkipsStaticDirectCall" {
		ctx.RegisterExternal(directKey, fn)
		activeDirect = selector
	} else {
		activeDirect = fn
	}
	return func() { activeDirect = old }
}

type builtinCalls struct {
	typ any
	sum int
}

func (b *builtinCalls) info(v any) { b.typ = v }
func (b *builtinCalls) ints(a ...int) {
	for _, v := range a {
		b.sum += v
	}
}

// TestRegisterBuiltin asserts the effects of both hooks outside main.
func (b *builtinCalls) check(o *outcome) {
	if o.Stage == "" && (b.typ != reflect.TypeOf("hello") || b.sum != 100) {
		o.Stage, o.Failure = "fixture", fmt.Sprintf("dump_info=%v dump_ints sum=%d", b.typ, b.sum)
	}
	*b = builtinCalls{}
}

// The corpus stores identical sources once. Replay with the location
// that selected the script so its companion uses the right test name.
func scriptsAt(report *corpus.Report, path, test, pkg string) iter.Seq[corpus.Script] {
	return func(yield func(corpus.Script) bool) {
		for _, s := range report.Scripts {
			if s.Package != pkg {
				continue
			}
			for _, loc := range s.Locations {
				if loc.Path == path && loc.Test == test {
					s.Location = loc
					if !yield(s) {
						return
					}
					break
				}
			}
		}
	}
}

func scriptsFor(report *corpus.Report, path, test, pkg string) []string {
	var out []string
	for s := range scriptsAt(report, path, test, pkg) {
		out = append(out, s.Source)
	}
	return out
}

type replayFixture struct {
	companion

	options compiler.Options
	out     *bytes.Buffer
	imports []sourceImport
	test    string
	tags    []string

	patches   []sourceImport
	builtins  builtinCalls
	pkg       *ixgo2.Program
	inst      *ixgo2.Instance
	budget    int
	callbacks *callbackTrace
	argFile   string
	fmtPatch  bool
	workers   *workerGate
	session   *mainSession
	lines     lineTasks
	inner     *innerCalls
	methods   *methodTrace
	receivers []methodInput
	mode      ixgo.Mode
}

func printAny(test string) bool {
	return test == "TestEnablePrintAny" || test == "TestUnsafeAndBuiltinProgram"
}

// Match the visibility of process-wide ixgo builtins to the bindings
// supplied to the candidate for this script.
func (f *replayFixture) customBuiltins() bool {
	return f.test == "TestBuiltin" || f.test == "TestRegisterBuiltin"
}

// Use identical host bindings for the generated Go text and the XGo AST.
func (f *replayFixture) bindScript(hosts ixgo2.Bindings) {
	if f.customBuiltins() {
		hosts["typeof"] = reflect.TypeOf
	}
	switch f.test {
	case "TestDqlXGo":
		bindDQL(hosts)
	case "TestBig":
		bindBigRat(hosts)
	case "tplGo":
		bindTpl(hosts)
	case "TestErrorWrap":
		bindErrorWrap(hosts)
	case "TestIoxLines":
		f.lines = bindLines(hosts)
	}
}

func (f *replayFixture) compile(s corpus.Script, report *corpus.Report, hosts ixgo2.Bindings) (*ixgo2.Program, error) {
	switch {
	case measuresLiveHeap(s):
		// The script collects before its baseline. Give objects left in
		// sync.Pool by earlier tests one extra cycle to leave the process heap.
		runtime.GC()
		fallthrough
	case s.Path == "interp_test.go" && (s.Test == "TestGCLoopValueReclamation" || s.Test == "TestGCChannelSafepoints"):
		f.mode |= ixgo.ExperimentalSupportGC
	case s.Path == "field_addr_cache_test.go" && s.Test == "TestFieldAddrCacheReleasesReceiver":
		f.mode |= ixgo.ExperimentalSupportGC | ixgo.EnableCachedReg
	}
	if s.Path == "testdata/recover2.go" {
		hosts["os.Getenv"] = emptyEnv
		// Breakpoint is an intrinsic here. An unexpected ErrYield fails the replay.
	}
	if s.Path == gshTests {
		f.test = s.Test
		if err := f.bindGsh(report, hosts); err != nil {
			return nil, err
		}
	}
	if err := f.attachImports(s, report, hosts); err != nil {
		return nil, err
	}
	if s.Path == "embed_test.go" {
		return compiler.CompileFilesWithEmbed(map[string]string{"main.go": s.Source}, hosts, os.DirFS(os.Getenv("IXGO_TEST_ROOT")))
	}
	if s.Package == "main" {
		switch s.Path {
		case "bytecode_test.go", "context_test.go", "direct_call_test.go", "interp_test.go", "execution_test.go", "instruction_test.go", "race_test.go", "transform/transform_test.go":
			f.test = s.Test
		}
	}
	if methodAndClosure(s) || s.Test == foldInt {
		f.test = s.Test
	}
	f.receivers = scriptReceiverInputs(s, f.test)
	if len(f.receivers) > 0 {
		f.options.ExposeMethods = true
	}
	if _, ok := methodCases[s.Test]; ok && (s.Path == "direct_call_test.go" || s.Path == "instruction_test.go") {
		f.test, f.methods = s.Test, new(methodTrace)
		if err := f.methods.bind(overrideCounter(f.test), hosts); err != nil {
			return nil, err
		}
	}
	f.bindScript(hosts)
	if s.Path == "repl_test.go" && s.Test == inspectTest && s.Package == "inspect" {
		f.test = inspectTest
		hosts["Host"] = inspectHost
	}
	if op := directOps[f.test]; op != nil {
		hosts[directKey] = op
	}
	switch f.test {
	case foldInt:
		hosts["external"] = unexpectedExternal
	case "TestRuntimeRefelct":
		hosts["run"] = ixgo2.MethodCallback{Name: "MainEntry", Invoke: invokeEntry}
	case "TestExternFunc":
		hosts["GetStub"] = newExternalStub
	case "TestUserFuncConvert":
		bindConverted(hosts)
	case "TestNoStrictMode":
		f.options.AllowUnused = true
	case "TestLinknameVar":
		n := 100
		hosts["pkg.e"] = &n
	case "TestBytecodeHostBindingProvenance":
		bindCaptures(hosts, 1, 2, 10)
	case "TestBytecodeHostLinkname":
		bindLinkedHost(hosts, 20, 2)
	case "TestBuildTags":
		if err := f.loadMessages(s, report, hosts); err != nil {
			return nil, err
		}
	case "TestExecutionTrackerFiltersBeforeSavingPosition", "TestExecutionTrackerGoexitInHostGoroutine",
		"TestExecutionTrackerRestoresAcrossHostCallback", "TestExecutionTrackerCloseIgnoresLateHostCallback":
		f.callbacks = new(callbackTrace)
		f.callbacks.bind(f.test, func(name string, fn any) { hosts[name] = fn })
	case sessionTest:
		f.session = new(mainSession)
		f.session.bind(hosts)
	case "TestExecutionTrackerCloseMultipleGoroutines":
		f.workers = new(workerGate)
		hosts["Hold"] = f.workers.hold
	case "TestExecutionTrackerRestoresAcrossInterpreters":
		if err := f.bindInner(s, report, hosts); err != nil {
			return nil, err
		}
	case "TestRegisterBuiltin":
		hosts["dump_info"] = ixgo2.Procedure{Signature: reflect.TypeOf(f.builtins.info), Invoke: func(args ...any) { f.builtins.info(args[0]) }}
		hosts["dump_ints"] = ixgo2.Procedure{Signature: reflect.TypeOf(f.builtins.ints), Invoke: func(args ...any) {
			for _, v := range args {
				f.builtins.ints(v.(int))
			}
		}}
	}

	if err := f.loadPatches(s, report, hosts); err != nil {
		return nil, err
	}
	f.options.ScalarType = reflectx.NamedTypeOf
	files := f.companion.files(s.Source)
	if f.argFile != "" {
		files["inputs.go"] = "package " + s.Package + "\n" + f.argFile
	}
	return f.options.CompileFiles(files, hosts)
}

func (f *replayFixture) register(ctx *ixgo.Context) error {
	for _, i := range f.imports {
		if err := i.register(ctx); err != nil {
			return err
		}
	}
	if f.methods != nil {
		ctx.Mode |= ixgo.DisableMemo
		ixgo.RegisterDirectCalls(methodPkg, f.methods.adapters(overrideCounter(f.test)))
	}
	if f.callbacks != nil {
		f.callbacks.bind(f.test, func(name string, fn any) { ctx.RegisterExternal("main."+name, fn) })
	}
	if f.workers != nil {
		ctx.RegisterExternal("main.Hold", f.workers.hold)
	}
	if f.inner != nil {
		ctx.RegisterExternal("main.CallInner", f.inner.reference)
	}
	switch f.test {
	case foldInt:
		ctx.RegisterExternal("test.external", unexpectedExternal)
	case fieldCacheTest:
		ctx.SetLeastCallForEnablePool(0)
	case "TestRuntimeRefelct":
		ctx.Mode |= ixgo.OptionLoadRutimeImethod
		ctx.RegisterExternal("main.run", runtimeEntry)
	case "TestExternFunc":
		ctx.RegisterExternal("main.GetStub", newExternalStub)
	case "TestUserFuncConvert":
		ctx.RegisterExternal("main.mytest1", plusPoint)
		ctx.RegisterExternal("main.mytest2", timesPoint)
	case "TestNoStrictMode":
		ctx.Mode |= ixgo.EnableNoStrict
	case "TestLinknameVar":
		n := 100
		ctx.RegisterExternal("pkg.e", &n)
	case "TestBytecodeHostBindingProvenance":
		n := 42
		ctx.RegisterExternal(bindingHost+".G", &n)
	case "TestBytecodeHostLinkname":
		registerLinkedHost(ctx, 20, 2)
	case "TestBuildTags":
		ctx.BuildContext.BuildTags = f.tags
		return ctx.AddImport(msgPath, msgDir())
	}
	for _, patch := range f.patches {
		if err := ctx.RegisterPatch(patch.path, patch.src); err != nil {
			return err
		}
	}
	return nil
}

func (f *replayFixture) reset(budget int) error {
	f.budget = budget
	if f.pkg != nil {
		i, err := f.pkg.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
		f.inst = i
		return err
	}
	return nil
}

func (f *replayFixture) call(name string, args ...ixgo2.Value) ixgo2.Value {
	fn, err := f.inst.Bind(name)
	if err != nil {
		panic(err)
	}
	v, err := invoke(fn, f.budget, args...)
	if err != nil {
		panic(err)
	}
	return v
}

func mainScript(t *testing.T, report *corpus.Report, path, test string) corpus.Script {
	t.Helper()
	for s := range scriptsAt(report, path, test, "main") {
		return s
	}
	t.Fatalf("missing %s in %s", test, path)
	return corpus.Script{}
}

func checkMainOutput(t *testing.T, path, test, want string) {
	t.Helper()
	report := scanCorpus(t)
	checkMain(t, report, mainScript(t, report, path, test), want)
}

func checkMain(t *testing.T, report *corpus.Report, s corpus.Script, want string) {
	t.Helper()
	r := replay(s, report)
	if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Name != "main" || r.Calls[0].Reference.Print != want {
		t.Fatalf("%s: %+v", s.Test, r)
	}
}

func cachedProgram(t testing.TB, p *ixgo2.Program) *ixgo2.Program {
	t.Helper()
	return reloadProgram(t, p, compiler.Options{})
}

func reloadProgram(t testing.TB, p *ixgo2.Program, opt compiler.Options) *ixgo2.Program {
	t.Helper()
	wire, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := opt.LoadBytecode(wire, nil)
	if err != nil {
		t.Fatal(err)
	}
	clear(wire)
	return loaded
}

func TestSharedScriptLocation(t *testing.T) {
	first := corpus.Location{Path: "first_test.go", Test: "TestFirst"}
	second := corpus.Location{Path: "second_test.go", Test: "TestSecond"}
	report := &corpus.Report{Scripts: []corpus.Script{{
		Location: first, Locations: []corpus.Location{first, second, {Path: second.Path, Test: second.Test, Line: 3}},
		Package: "main", Source: "package main\nfunc main() {}",
	}}}
	got := mainScript(t, report, second.Path, second.Test)
	if got.Location != second || report.Scripts[0].Location != first {
		t.Fatal("replay must use its own location without changing the corpus")
	}
	if src := scriptsFor(report, second.Path, second.Test, "main"); !slices.Equal(src, []string{got.Source}) {
		t.Fatal("duplicate script", src)
	}
}
