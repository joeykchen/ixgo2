//go:build !js && !wasip1

package main

import (
	"bytes"
	"fmt"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

func TestHostHelperNames(t *testing.T) {
	g := newGenerator()
	g.splitRuntime("example.org/host/runtime")
	g.reserved["Instantiate"] = true // Existing factory.
	g.imports["Instantiate_"] = types.NewPackage("example.org/project", "Instantiate_")
	if got := g.hostHelper("Instantiate"); got != "Instantiate__" || !g.reserved[got] {
		t.Fatal(got)
	}
	if got := g.hostHelper("NewBuilder"); got != "NewBuilder" || !g.frontend.reserved[got] {
		t.Fatal(got)
	}
}

func TestPlayerImports(t *testing.T) {
	for _, tc := range []struct {
		reflect, constants bool
	}{
		{}, {true, false}, {false, true}, {true, true},
	} {
		g := newGenerator()
		g.splitRuntime("example.org/host/runtime")
		g.image = image.Requirements{Hosts: map[string]bool{}, ScriptReflection: tc.reflect, ExactConstants: tc.constants}
		if err := g.embedHost("api.zip", sourcefs.Context{}, nil); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(g.initImports, runtimePath+"/scriptreflect") != tc.reflect ||
			slices.Contains(g.initImports, runtimePath+"/exactconst") != tc.constants {
			t.Errorf("requirements %+v: imports %v", g.image, g.initImports)
		}
	}
}

func testGeneratedHost(t *testing.T, flags string, files map[string]string) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files["host.go"] = "package host\n//go:generate go run github.com/joeykchen/ixgo2/cmd/ixgo2gen " + flags + "\n"
	files["go.mod"] = fmt.Sprintf(`module example.org/host
go 1.26.0
require github.com/joeykchen/ixgo2 v0.0.0
replace github.com/joeykchen/ixgo2 => %q
`, filepath.ToSlash(root)) + files["go.mod"]
	dir := testModule(t, files)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	run("generate", ".")
	run("test", "-count=1", ".")
	if !slices.Contains(strings.Fields(flags), "-runtime") {
		return
	}
	for _, dep := range strings.Fields(run("list", "-deps", "./runtime")) {
		switch dep {
		case "github.com/joeykchen/ixgo2/compiler", "github.com/joeykchen/ixgo2/xgo", "github.com/joeykchen/ixgo2/xgofront":
			t.Errorf("generated runtime depends on %s", dep)
		}
	}
	run("test", "-tags=ixgo2_noreflect", "./runtime")
	if files["preview/main.go"] != "" {
		// A program using only the source host must not link publication data.
		preview := filepath.Join(t.TempDir(), "preview")
		run("build", "-ldflags=-s -w", "-o", preview, "./preview")
		binary, err := os.ReadFile(preview)
		if err != nil {
			t.Fatal(err)
		}
		id, err := os.ReadFile(filepath.Join(dir, "publish.id"))
		if err != nil || len(id) != 8 {
			t.Fatal("missing contract id", err)
		}
		if bytes.Contains(binary, id) {
			t.Fatal("source host retained the publication contract table")
		}
		if bytes.Contains(binary, []byte("/internal/engine/image.encodeProgram")) {
			t.Fatal("source host retained the bytecode writer")
		}
	}
	if files["runtime/specialized_test.go"] == "" {
		return
	}
	image := filepath.Join(dir, "ledger.ixb")
	overlay := filepath.Join(t.TempDir(), "bindings.json")
	t.Setenv("IXGO2GEN_IMAGE", image)
	t.Setenv("IXGO2GEN_OVERLAY", overlay)
	run("generate", ".")
	t.Setenv("IXGO2GEN_CHECK", "1")
	run("generate", ".")
	run("test", "-tags=ixgo2_noreflect,specialized", "-overlay="+overlay, "./runtime")
	// Publishing must leave both generated packages available to other projects.
	t.Setenv("IXGO2GEN_IMAGE", "")
	t.Setenv("IXGO2GEN_OVERLAY", "")
	run("generate", ".")
}

// The player is a separate binary. Importing the compiler in the test
// process would otherwise keep the optional script libraries alive.
func TestTrimScriptReflection(t *testing.T) {
	testGeneratedHost(t, "host -runtime", map[string]string{
		"gox.mod":          "xgo 1.8.0\nproject main.book Book example.org/host/ledger\n",
		"ledger/ledger.go": "package ledger; type Book struct{}; func (*Book) Count() int {return 42}",
		"host_test.go": `package host
import (
 "os"
 "testing"
 "github.com/joeykchen/ixgo2/compiler"
 ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestWrite(t *testing.T) {
 src:="package main; import \"reflect\"; const Third=1.0/3; func main(){if reflect.ValueOf(42).Int()!=42 {panic(1)}}"
 p,err:=(compiler.Options{ExposeMethods:true}).CompileFiles(map[string]string{"main.go":src},nil)
 if err!=nil { t.Fatal(err) }
 data,err:=ixgo2.MarshalBytecode(p)
 if err!=nil { t.Fatal(err) }
 if err=os.WriteFile("ledger.ixb",data,0600);err!=nil { t.Fatal(err) }
}`,
		"runtime/specialized_test.go": `package runtime
import (
 "os"
 "testing"
 ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestRun(t *testing.T) {
 data,err:=os.ReadFile("../ledger.ixb")
 if err!=nil {t.Fatal(err)}
 p,err:=ixgo2.LoadBytecode(data)
 if err!=nil {t.Fatal(err)}
 if v,ok:=p.Const("Third");!ok || v.ExactString()!="1/3" {t.Fatal(v,ok)}
 if code,err:=p.RunMain();code!=0 || err!=nil {t.Fatal(code,err)}
}`,
	})
}

// Start with a standalone Go framework and a gox.mod. The host supplies
// neither a binding manifest nor script declarations for the class launcher.
func TestGenerateHost(t *testing.T) {
	// Exercise contract positions before and after trimming a large group.
	var extra strings.Builder
	for i := range 31 {
		fmt.Fprintf(&extra, "func Spare%d(n int)int{return n}\n", i)
	}
	testGeneratedHost(t, "host -runtime -- ./extra/v2", map[string]string{
		"gox.mod": "xgo 1.8.0\n\nproject main.ledger Ledger example.org/host/ledger\n\nproject main.note Note example.org/host/ledger\n",
		"ledger/ledger.go": `package ledger
const XGoPackage = true
const Rate = 7
type Ledger struct{ total int }
func (l *Ledger) Credit(n int) { l.total += n }
func (l *Ledger) Total() int { return l.total }
//ixgo:exclude
func Private() {}
type Note struct{}
func XGot_Note_Main(n interface{ MainEntry() }) {n.MainEntry()}
var Last, Starts int
func Publish(n int) { Last = n }
func Finalize(amount int, publish func(int)) { if publish != nil { defer publish(amount) } }
var Ready bool
func XGot_Ledger_Main(l interface{ MainEntry() }) { Starts++; l.MainEntry() }
`,
		"extra/v2/extra.go": `package extra
import "example.org/host/ledger"
const Count int = 7
const Max = 1<<64-1
const Half = 0.5
const Currency = "credits"
const Enabled = true
const Third = 1.0/3
const Huge = 1<<80
func init() { ledger.Ready = true }
func Unused() {}
` + extra.String(),
		"ledger/first.go": "package ledger; func First[T any](x, y T) T { return x }",
		"ledger/balance.go": `package ledger
type Reader interface { Total() int }
func Balance(r Reader) int { return adjust(r.Total()) }
const offset = 2
func adjust(n int) int { return n + offset }
`,
		"runtime/specialized_test.go": `//go:build specialized

package runtime
import "testing"
func TestSpecialized(t *testing.T) {
    h:=NewHost()
    _,b,err:=h.Snapshot()
if err!=nil || b["example.org/host/extra/v2.Unused"] != nil || h.DefaultContract("example.org/host/extra/v2.Unused")!=0 { t.Fatal("unused adapter kept") }
    n:=0;for range BindingContracts {n++}; if n>25 {t.Fatal("unused contracts kept")}
}
`,
		"runtime/runtime_test.go": `package runtime
import (
    "encoding/binary"
    "os"
    "testing"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    "example.org/host/ledger"
)
func TestReload(t *testing.T) {
    extra:=ixgo2.ExtensionSpec{PackagePath:"example.org/billing", Bindings:func()ixgo2.Bindings{return nil}}
    specs:=[]ixgo2.ExtensionSpec{extra}
custom:=NewHost(specs...)
    if n:=testing.AllocsPerRun(50,func(){if NewHost().Target==""{t.Fatal("missing target")}});n!=0{t.Fatalf("default host allocated %v times",n)}
clear(specs)
    if paths:=custom.ExtensionPaths();len(paths)!=1 || paths[0]!=extra.PackagePath || len(NewHost().ExtensionPaths())!=0 {t.Fatal("shared extension list", paths)}
    entries:=[]string{"main","Run","main"}
    custom.Entries=entries
release:=custom.Clone()
    entries[0]="changed"
    if len(release.Entries)!=3 || release.Entries[0]!="main" || release.Entries[1]!="Run" || release.Entries[2]!="main" { t.Fatal("release entries were not copied",release.Entries) }
    if !ledger.Ready { t.Fatal("package initialization lost") }
    h:=NewHost()
    _,b,err:=h.Snapshot()
if err!=nil{t.Fatal(err)}
    if _,ok:=b["example.org/host/extra/v2.Count"];ok {t.Fatal("compiler literal leaked into the player")}
    if h.Target!="js/wasm"{ t.Fatal(h.Target) }
    contract,err:=os.ReadFile("../publish.id")
    if err!=nil || h.DefaultContract("example.org/host/ledger.Publish")!=binary.NativeEndian.Uint64(contract) {t.Fatal("adapter changed",err)}
    want,err:=os.ReadFile("../ledger.id")
    if err!=nil || b["example.org/host/ledger"]!=ixgo2.SourceFingerprint(want){t.Fatal("mismatched source",err)}
    data,err:=os.ReadFile("../ledger.ixb")
    if err!=nil {t.Fatal(err)}
    if code,err:=h.RunBytecode(data); err!=nil || code!=0 || ledger.Last!=42 { t.Fatal(code,err,ledger.Last) }
    ledger.Last=0
    p,m,err:=h.Inspect(data)
    if err!=nil {t.Fatal(err)}
    if len(m.Entries)!=1 || m.Entries[0]!="main" {t.Fatal(m.Entries)}
    delete(b,"example.org/host/ledger.Publish")
    clear(Bindings())
    if _,err:=NewHost().LoadBytecode(data);err!=nil {t.Fatal("modified the publisher through a private table",err)}
    h.Contracts=map[string]uint64{"example.org/host/ledger.Publish":42}
    fresh:=NewHost()
    if _,err:=fresh.Load(data,m);err!=nil{t.Fatal("shared bytecode tables",err)}
    if _,err:=h.Load(data,m);err==nil{t.Fatal("missing contract override")}
    i,err:=p.New()
    if err!=nil {t.Fatal(err)}
    var parameter ixgo2.DebugInfo
    i.SetDebug(func(d ixgo2.DebugInfo) {
        if d.Name()=="n" { parameter=d }
    })
    if _,err:=i.RunMain();err!=nil || ledger.Last!=42 {t.Fatal(ledger.Last,err)}
    if parameter.Register()<0 || !parameter.Pos().IsValid() {t.Fatal("missing adjust parameter")}
}
`,
		"preview/main.go": `package main
import "example.org/host"
func main() { p,err:=host.NewBuilder().Compile(nil); if err==nil {p.RunSession()} }
`,
		"notes/main.note":     "publish 17",
		"scripts/main.ledger": "credit 4*Rate\ncredit 2*Rate\nfinalize first(balance(this)-2, 0), value => { publish value }\n",
		"host_test.go": `package host
import (
    "encoding/binary"
    "maps"
    "os"
    "testing"
    "github.com/joeykchen/ixgo2/compiler"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    "example.org/host/ledger"
)
func TestRun(t *testing.T) {
    h := NewHost()
    const prefix = "example.org/host/extra/v2."
    for name, want := range map[string]any{"Count":int64(7),"Max":^uint64(0),"Half":0.5,"Currency":"credits","Enabled":true} {
        if v:=h.Bindings[prefix+name];v!=want {t.Fatalf("literal %s = %#v, want %#v",name,v,want)}
    }
    const exact = "package main; import \"example.org/host/extra/v2\"; const one int = extra.Third*3; const two int = extra.Huge >> 79; const max uint64 = extra.Max; const count int8 = extra.Count"
    if _,err:=compiler.Compile("exact.go",exact,h.Bindings); err!=nil {t.Fatal(err)}
    if h.Bindings["example.org/host/ledger.Finalize"]!=nil { t.Fatal("synchronous block stayed native") }
    contracts:=maps.Collect(BindingContracts)
    if len(contracts)<31 {t.Fatal("missing contracts",len(contracts))}
    publish:=contracts["example.org/host/ledger.Publish"]
    if publish==0 || contracts["example.org/host/extra/v2.Unused"]==0 {t.Fatal(contracts)}
    clear(contracts)
    if BindingContract("example.org/host/ledger.Publish")!=publish {t.Fatal("shared writable contracts")}
    if n:=testing.AllocsPerRun(100,func(){ if BindingContract("example.org/host/ledger.Publish")!=publish || BindingContract("missing")!=0 { t.Fatal("contract lookup") }}); n!=0 {t.Fatal("lookup allocated",n)}
    if err:=os.WriteFile("publish.id",binary.NativeEndian.AppendUint64(nil,publish),0600);err!=nil {t.Fatal(err)}
    if h.Bindings["example.org/host/extra/v2.Unused"] == nil { t.Fatal("full adapter missing") }
    h.Frontend.API[0] ^= 1
    clear(h.Bindings["example.org/host/ledger"].(ixgo2.SourcePackage))
    clear(h.Bindings)
    if h.Frontend.API[0] == NewHost().Frontend.API[0] { t.Fatal("hosts share writable archive bytes") }
    for _, tc := range []struct{ dir string; want int }{{"scripts", 42}, {"notes", 17}} {
        host := NewHost()
        if _, ok := host.Bindings["example.org/host/ledger.Private"]; ok { t.Fatal("excluded function") }
        if tc.dir=="scripts" {
            p,err:=host.CompileFS(os.DirFS(tc.dir))
            if err!=nil {t.Fatal(err)}
            id:=host.Bindings["example.org/host/ledger"].(ixgo2.SourcePackage).Fingerprint()
            if err:=os.WriteFile("ledger.id",[]byte(id),0600);err!=nil {t.Fatal(err)}
            data,err:=MarshalBytecode(p)
            if err!=nil {t.Fatal(err)}
            if err:=os.WriteFile("ledger.ixb",data,0600);err!=nil {t.Fatal(err)}
            if code, err := p.RunMain(); code != 0 || err != nil { t.Fatal(code, err) }
        } else {
            p,err:=NewBuilder().Open(os.DirFS(tc.dir))
            if err!=nil {t.Fatal(err)}
            if code,err:=p.RunSession(); code!=0 || err!=nil {t.Fatal(code,err)}
        }
        if ledger.Last != tc.want || ledger.Starts != 1 { t.Fatal(ledger.Last, ledger.Starts) }
    }
}
`,
	})
}

func TestGeneratedValuePointers(t *testing.T) {
	testGeneratedHost(t, "host -- ./mirror", map[string]string{
		// The extra package shares the framework name. Its inferred unwrap
		// helper must still resolve to the framework's value implementation.
		"mirror/api.go": "package ledger; func Read(v any) any { return v }",
		"gox.mod":       "xgo 1.8.0\nproject main.plan Plan example.org/host/ledger\nclass -embed *.task TaskBase\n",
		"ledger/plan.go": `package ledger
const XGoPackage = true
type Plan struct{}
type TaskBase struct{}
func XGot_Plan_Main(p interface{ MainEntry() }, jobs ...interface{ Main() }) {}
`,
		"ledger/counter.go": `package ledger
type Counter struct{ n int }
func NewCounter(n int) Counter { return Counter{n} }
func (v Counter) N() int { return v.n }
func (v *Counter) CopyFrom(src *Counter) { *v = *src }
func (v *Counter) Update(src *Counter) bool { v.n++; src.n++; return v == src }
func Inc(v *Counter) { v.n++ }
func Same(a,b *Counter) bool { return a == b }
func Swap(a,b *Counter) { *a, *b = *b, *a }
var saved *Counter
func Save(v *Counter) { saved = v }
func Bump() { saved.n++ }
func (v *Counter) ReadAndBump() int { var before = v.n; Bump(); return before }
`,
		"ledger/value.go": `package ledger
type Value struct{ data any }
func NewValue(v any) Value {
    if x, ok := v.(Value); ok { return x }
    return Value{data: v}
}
func (v Value) Raw() any { return v.data }
func (v *Value) Set(x any) { if v != nil { *v = NewValue(x) } }
func Echo(v any) any { return v }
func Equal(a, b any) bool { return a == b }
`,
		"counters.xgo": `package main
import "example.org/host/ledger"
import mirror "example.org/host/mirror"
func Run() {
    var a ledger.Counter
    ledger.Inc(&a)
    b := a
    if a.N()!=1 || ledger.Same(&a,&b) || !ledger.Same(&a,&a) { panic("counter identity") }
    if ledger.Same(&a,nil) || !ledger.Same(nil,nil) { panic("nil pointer") }
    if !a.Update(&a) || a.N()!=3 || b.N()!=1 { panic("receiver alias") }
    ledger.Swap(&a,&b)
    if a.N()!=1 || b.N()!=3 { panic("swap") }
    ledger.Save(&a)
    a = ledger.NewCounter(4)
    ledger.Bump()
    if a.N()!=5 { panic("retained pointer") }
    if a.ReadAndBump()!=5 || a.N()!=6 { panic("saved pointer update lost") }
    v := ledger.NewValue(42)
    if mirror.Read(v) != 42 { panic("framework unwrap") }
    if ledger.Echo(v) != 42 || ledger.Echo(&v) != &v { panic("unwrap identity") }
    if !ledger.Equal(v, 42) || ledger.Equal(&v, 42) { panic("unwrap comparison") }
}
`,
		"host_test.go": `package host

import (
    "os"
    "testing"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestPointers(t *testing.T) {
    src, err := os.ReadFile("counters.xgo")
    if err != nil { t.Fatal(err) }
    h := NewHost()
    p, err := h.Compile(map[string][]byte{"main.xgo":src})
    if err != nil { t.Fatal(err) }
    data, err := ixgo2.MarshalEntryPoints(p, "Run")
    if err != nil { t.Fatal(err) }
    q, err := h.LoadBytecode(data)
    if err != nil { t.Fatal(err) }
    for _, code := range []*ixgo2.Program{p,q} {
        i, err := code.New()
        if err != nil { t.Fatal(err) }
        f, err := i.Bind("Run")
        if err != nil { t.Fatal(err) }
        if _, err := f.Call(); err != nil { t.Fatal(err) }
    }
}
`,
	})
}

// A framework can hand its initialized project back to the application
// instead of entering its native launcher or requiring a script shim.
func TestGeneratedProjectFactory(t *testing.T) {
	testGeneratedHost(t, "host -classpkg classes", map[string]string{
		"gox.mod": "xgo 1.8.0\n\nproject main.plan Plan example.org/host/jobs\nclass -embed *.task Task\n",
		"jobs/jobs.go": `package jobs

const XGoPackage = true

type Plan struct{ Count int }
type Task struct{}

func (p *Plan) Add(n int) { p.Count += n }
func XGot_Plan_Main(p interface{ MainEntry() }, tasks ...interface{ Main() }) {
	panic("native launcher")
}
`,
		"host_test.go": `package host

import "testing"

func TestProject(t *testing.T) {
	p, plan, err := NewHost().CompileProject(map[string][]byte{
		"main.plan":  []byte("var total int\ntotal = Batch.cost()\nadd total\n"),
		"Batch.task": []byte("func cost() int { return 3 }\n"),
	})
	if err != nil { t.Fatal(err) }
	if plan.Factory != "XgoNewPlan" || len(plan.Works) != 1 || plan.Works[0].Name != "Batch" || len(plan.Root.Fields) != 1 || plan.Root.Fields[0].Name != "total" {
		t.Fatal(plan)
	}
	i, err := p.New()
	if err != nil { t.Fatal(err) }
    handle,err:=XgoNewPlan(i)
    if err!=nil {t.Fatal(err)}
    handle.MainEntry()
    total:=handle.XGoFieldPtr("total").(*int)
    if *total != 3 || handle.Count!=3 {t.Fatal(handle,*total)}
}
`,
	})
}

// Start without a bridge or binding manifest, then compile real scripts.
func TestGenerateDynamicHost(t *testing.T) {
	testPlanner(t, plannerCase{methods: "Main()", extraCommands: true})
}

func TestGenerateAnonymousWork(t *testing.T) {
	testPlanner(t, plannerCase{sharedExt: true})
}

func TestGenerateNonEmbeddedWork(t *testing.T) {
	testPlanner(t, plannerCase{nonEmbedded: true, wildcard: true})
}

func TestGenerateDynamicHooks(t *testing.T) {
	testPlanner(t, plannerCase{methods: "Main(); Assign(int)", hooks: true})
}

func TestSelectedClassHooks(t *testing.T) {
	for _, tc := range []plannerCase{
		{methods: "Main()", selection: "fields"},
		{methods: "Main()", selection: "groups"},
		{methods: "Main(); Assign(int); OpsClassName() string; OpsCloneMain(Task)", selection: "name,clone"},
	} {
		t.Run(tc.selection, func(t *testing.T) {
			testPlanner(t, tc)
		})
	}
}

func TestCloneOnlyHostCopiesValues(t *testing.T) {
	testGeneratedHost(t, "host -runtime -classhooks=Ops:clone", map[string]string{
		"gox.mod": "xgo 1.8.0\nproject main.plan Plan example.org/host/jobs\nclass -embed *.task TaskBase\n",
		"jobs/jobs.go": `package jobs
const XGoPackage = true
type Plan struct{}
type TaskBase struct{ Total int }
type Task interface{ Main() }
func XGot_Plan_Main(p interface{ MainEntry() }, tasks ...Task) {}
func (w *TaskBase) Record(n int) { w.Total=n }
type Counter struct{ data []int }
func NewCounter() Counter {return Counter{[]int{0}}}
func (c *Counter) CopyFrom(source *Counter) {c.data=append([]int(nil), source.data...)}
func (c Counter) Next() int { c.data[0]++; return c.data[0] }
`,
		"dynjobs/fields.go": `package dynjobs
func HasField(p *Plan, task *Task, name string) bool {
    return p.data.FieldPtr(name)!=nil || task.data.FieldPtr(name)!=nil
}
`,
		"host_test.go": `package host
import (
    "testing"
    "example.org/host/dynjobs"
    hostrt "example.org/host/runtime"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestCopy(t *testing.T) {
    code, plan, err := NewHost().CompileProject(map[string][]byte{
        "main.plan":[]byte("var (\nQueue []*Batch\ntotal int\nc = NewCounter()\n)\ntotal=1\n"),
        "Batch.task":[]byte("var (\nn int\nc = NewCounter()\n)\nn++\nrecord c.next()\n"),
    })
    if err != nil { t.Fatal(err) }
    if len(plan.Root.Fields)!=0 || len(plan.Groups)!=0 || len(plan.Works[0].Fields)!=1 || plan.Works[0].Fields[0].Name!="c" {
        t.Fatalf("expected only the named copy rule: %+v",plan)
    }
    if f:=plan.Works[0].Fields[0]; f.Clone=="" || f.Pointer!="" {
        t.Fatalf("expected a copy method without an address method: %+v",f)
    }
    data,err:=MarshalBytecode(code)
    if err!=nil { t.Fatal(err) }
    reloaded,err:=hostrt.NewHost().LoadBytecode(data)
    if err!=nil { t.Fatal(err) }
    for _, prog:=range []*ixgo2.Program{code,reloaded} {
        p,err:=hostrt.Instantiate(ixgo2.Execution{Code:prog})
        if err!=nil {t.Fatal(err)}
        parent:=p.Original("Batch")
        parent.Main()
        if dynjobs.HasField(p,parent,"c") {
            t.Fatal("copy-only class retained a live field")
        }
        for range 2 {
            child:=p.NewWork("Batch")
            child.OpsCloneMain(parent)
            if parent.Total!=1 || child.Total!=2 { t.Fatal(parent.Total,child.Total) }
        }
    }
}
`,
	})
}

func TestHostConflictingHookPrefixes(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "ixgo2gen.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build ixgo2gen: %v\n%s", err, out)
	}
	files := map[string]string{
		"go.mod":  "module example.org/app\ngo 1.26.0\n",
		"gox.mod": "xgo 1.8.0\nproject main.plan Plan example.org/app/jobs\nclass -embed *.task TaskBase\n",
		"jobs/jobs.go": `package jobs
const XGoPackage = true
func Version() string { return "1" }
type Plan struct{}
type TaskBase struct{}
type Task interface { Main(); JobClassName() string }
type Project interface { MainEntry(); AppGroupClass(string) string }
`,
		"jobs/entry.go":                "package jobs\nfunc XGot_Plan_Main(p Project, tasks ...Task) {}\n",
		"host/api.zip":                 "previous archive",
		"host/bindings_gen.go":         "package host\n",
		"host/runtime/bindings_gen.go": "package runtime\n",
		"host/dynjobs/classes_gen.go":  "package dynjobs\n",
	}
	t.Chdir(testModule(t, files))
	t.Setenv("GOFILE", "")
	t.Setenv("IXGO2GEN_CHECK", "")
	for _, args := range [][]string{{"host", "-o", "host"}, {"host", "-o", "host", "-runtime"}} {
		out, err := exec.Command(bin, args...).CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 1 || !bytes.Contains(out, []byte(`conflicting class hook prefixes "Job" and "App"`)) {
			t.Errorf("ixgo2gen %v: expected a hook conflict, got %v\n%s", args, err, out)
		}
		for name, want := range files {
			if got, err := os.ReadFile(name); err != nil || string(got) != want {
				t.Errorf("ixgo2gen %v changed %s: %v", args, name, err)
			}
		}
	}
	// Without a class launcher the same framework can still export Version.
	if err := os.Remove("jobs/entry.go"); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "host", "-o", "plain").CombinedOutput(); err != nil {
		t.Fatalf("plain host: %v\n%s", err, out)
	}
	src, err := os.ReadFile("plain/bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "jobs.Version", `[]string{"main"}`)
}

func TestClassEntryFailurePreservesHost(t *testing.T) {
	const library = `package jobs
const XGoPackage = true
type Plan struct{}
type TaskBase struct{}
type Task interface { Main(); Assign(int) }
func (*TaskBase) Assign(int) {}
func XGot_Plan_Main(p interface{MainEntry()}, tasks ...Task) {}
`
	t.Chdir(testModule(t, map[string]string{
		"go.mod":       "module example.org/app\ngo 1.26.0\n",
		"gox.mod":      "xgo 1.8.0\nproject main.plan Plan example.org/app/jobs\nclass -embed *.task TaskBase\n",
		"jobs/jobs.go": library,
	}))
	t.Setenv("GOFILE", "")
	t.Setenv("IXGO2GEN_CHECK", "")
	cmd := generatorCommand("host", "-o", "host", "-classpkg", "classes", "-runtime")
	if err := cmd(); err != nil {
		t.Fatal(err)
	}
	// The framework itself still builds. Only the generated work class
	// would violate the launcher's new interface.
	bad := strings.Replace(library, "Assign(int)", "Assign(string)", 1)
	if err := os.WriteFile("jobs/jobs.go", []byte(bad), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"-check"}} {
		if err := cmd(args...); err == nil || !strings.Contains(err.Error(), "Assign") {
			t.Fatalf("expected a method mismatch, got %v", err)
		}
	}
	if err := os.WriteFile("jobs/jobs.go", []byte(library), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-check"); err != nil {
		t.Fatalf("failed generation changed a working host: %v", err)
	}
}

type plannerCase struct {
	methods                           string
	selection                         string
	nonEmbedded, extraCommands, hooks bool
	sharedExt, wildcard               bool
}

func testPlanner(t *testing.T, tc plannerCase) {
	t.Helper()
	files := map[string]string{}
	decl, work := "", "interface{ Main() }"
	if tc.methods != "" {
		decl, work = "type Task interface { "+tc.methods+" }", "Task"
	}
	embed := "-embed "
	if tc.nonEmbedded {
		embed = ""
	}
	extra, total := "", "6"
	if tc.extraCommands {
		// A project can declare extra command packages alongside the bases.
		extra, total = " example.org/host/cost", "double(3)"
		files["cost/cost.go"] = "package cost\nfunc Double(n int) int { return 2*n }\n"
	}
	var flags, fields, update, before, after, runtimeImport, projectMethods string
	factory := "Instantiate"
	if tc.selection != "" {
		flags, fields = "-classhooks Ops:"+tc.selection, `Queue []*Batch\n`
		switch tc.selection {
		case "fields":
			projectMethods = "; OpsFieldPtr(string) any"
			// The native Group method must remain visible on the wrapper.
			files["planner/group.go"] = "package planner\nfunc (*Plan) Group() int { return 42 }"
			after = `
    if len(plan.Groups)!=0 || plan.Works[0].CanClone || p.Group()!=42 || *p.OpsFieldPtr("total").(*int)!=6 {
        t.Fatal("fields-only host lost its live field or native method")
    }`
		case "groups":
			projectMethods = "; OpsGroupClass(string) string; OpsSetGroup(string, []Task)"
			after = `
    if len(plan.Groups)!=1 || len(plan.Works[0].Fields)!=0 || plan.Works[0].CanClone || p.OpsGroupClass("Queue")!="Batch" { t.Fatal(plan) }
    item:=p.NewWork("Batch")
    p.OpsSetGroup("Queue", []planner.Task{item})
    item.Main()
    if item.Units!=10 || p.Group("Queue")[0]!=item {t.Fatal("groups-only host did not attach the new task")}`
		case "name,clone":
			after = `
    if len(plan.Groups)!=0 || len(plan.Works[0].Fields)!=0 || !plan.Works[0].CanClone { t.Fatal(plan) }
    child:=p.NewWork(batch.OpsClassName())
    child.OpsCloneMain(batch)
    if child.Units!=11 || batch.Units!=10 { t.Fatal("clone lost its parent state") }`
		}
	}
	if tc.hooks {
		runtimeImport, factory = `hostrt "example.org/host/runtime"
    "os"`, "hostrt.Instantiate"
		flags, fields = "-runtime", `Queue []*Batch\nresult Cell\n`
		update = `result.Set(total)\nwatch v => { if c,ok := v.(Cell); ok { return c.Raw() == total }; return v == Batch || v == this }\n`
		// The framework owns its storage and consumes only the hooks it needs.
		files["planner/hooks.go"] = `package planner
type Clone interface { XGoCloneMain(Task) }
type Groups interface {
    XGoGroupClass(string) string
    XGoSetGroup(string, []Task)
}
`
		files["planner/values.go"] = `package planner
import impl "example.org/host/planner/internal/store"
type Cell = impl.Box
func NewCell(x any) Cell { return impl.NewBox(x) }
var Check func(any) bool
func (*Plan) Watch(check func(any)bool) { Check = check }
`
		files["planner/internal/store/box.go"] = `package store
type Box struct{ data any }
func NewBox(v any) Box { return store(peel(v)) }
func store(x any) Box { return Box{data:x} }
func (b Box) Raw() any { return b.data }
func (b *Box) Set(v any) { if b == nil { return }; b.data = peel(v) }
`
		files["planner/internal/store/peel.go"] = `package store
func peel(v any) any { if v,ok := v.(Box); ok { return v.Raw() }; return v }
`
		files["runtime/specialized_test.go"] = `//go:build specialized

package runtime
import (
    "os"
    "slices"
    "testing"
    "example.org/host/planner"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestValueReload(t *testing.T) {
    const name = "example.org/host/planner.Cell"
    if Bindings()[name]==nil || BindingContract(name)==0 { t.Fatal("missing value binding") }
    const getter = "example.org/host/planner.XgoPlanCounted"
    if _,ok:=Bindings()[getter].(ixgo2.HostGetter[int]);!ok || BindingContract(getter)==0 {t.Fatal("missing specialized getter")}
    data,err:=os.ReadFile("../ledger.ixb")
    if err!=nil { t.Fatal(err) }
    names,err:=ixgo2.BytecodeImports(data)
    if err!=nil { t.Fatal(err) }
    calls:=Bindings()
    for _,method:=range []string{"PlanClear","PlanAdd","PlanCounted","TaskBaseReady","TaskBaseAssign"} {
        key:="example.org/host/planner.Xgo"+method
        used:=slices.Contains(names,key)
        if used && (method=="PlanClear" || method=="TaskBaseReady") { t.Fatalf("unused method kept in player: %s",key) }
        if (calls[key]!=nil)!=used || (BindingContract(key)!=0)!=used { t.Fatalf("%s: imported=%v",key,used) }
    }
    p,err:=NewHost().LoadBytecode(data)
    if err!=nil { t.Fatal(err) }
    project,err:=Instantiate(ixgo2.Execution{Code:p})
    if err!=nil || project==nil {t.Fatal(err)}
    project.Main()
    if !planner.Check(planner.NewCell(6)) || planner.Check(planner.NewCell(7)) {t.Fatal("reloaded cell")}
}
`
		before = `
    data,err:=MarshalBytecode(code)
    if err!=nil { t.Fatal(err) }
    release:=hostrt.NewHost()
    tools:=xgo.ExtensionSpec{PackagePath:"example.org/tools/v2",Declarations:"package tools",Bindings:func()ixgo2.Bindings{return nil}}
    rt:=ixgo2.ExtensionSpec{PackagePath:tools.PackagePath,Bindings:tools.Bindings}
    opts,exts,err:=ProjectExtensions(xgo.ProjectExtension{Source:tools,Runtime:rt})
    if err!=nil {t.Fatal(err)}
    if _,err:=NewHost().With(opts...);err!=nil || len(exts)!=1 || exts[0].PackagePath!=tools.PackagePath {t.Fatal("paired registration",err)}
    pub,err:=ixgo2.Publish(code,release)
    if err!=nil || string(pub.Data)!=string(data) { t.Fatal("published a different image",err) }
    m:=pub.Manifest
    if len(m.Entries)!=2 || m.Entries[0]!=hostrt.XgoNewPlanEntry || m.Entries[1]!="main" { t.Fatal(m.Entries) }
    if _,err:=release.Load(data,m);err!=nil{t.Fatal(err)}
    m.Entries=[]string{"main"}
    if _,err:=release.Load(data,m);err==nil{t.Fatal("accepted omitted factory")}
    if err:=os.WriteFile("ledger.ixb",data,0600);err!=nil { t.Fatal(err) }
    if len(plan.Groups) != 1 || plan.Groups[0].Field != "Queue" || plan.Groups[0].Class != "Batch" || !plan.Works[0].CanClone { t.Fatal(plan) }
    var groups planner.Groups = p
    if groups.XGoGroupClass("Queue") != batch.XGoClassName() || p.XGoFieldPtr("Batch") != batch {
        t.Fatal("lost group declaration or original task")
    }
    total := p.XGoFieldPtr("total").(*int)
    result := p.XGoFieldPtr("result").(*any)
    n := batch.XGoFieldPtr("n").(*int)
    if *total != 0 || *n != 0 || *result != nil { t.Fatal("factory ran callbacks") }`
		after = `
    if *total != 6 || *n != 10 || *result != 6 { t.Fatal("stale live fields", *total, *n, *result) }
    child := p.NewWork(batch.XGoClassName())
    var clone planner.Clone = child
    clone.XGoCloneMain(batch)
    if !planner.Check(planner.NewCell(6)) || planner.Check(planner.NewCell(7)) { t.Fatal("native cell lost its script type") }
    if !planner.Check(p) || !planner.Check(batch) || planner.Check(child) {
        t.Fatal("callback lost project or work identity")
    }
    if *n != 10 || child.Units != 11 || *child.XGoFieldPtr("n").(*int) != 11 {
        t.Fatal("clone did not preserve independent script state")
    }
    // Simulate a native framework copying the entire original.
    copied := *batch
    item := &copied
    groups.XGoSetGroup("Queue", []planner.Task{item})
    item.Main()
    if group := p.Group("Queue"); len(group) != 1 || group[0] != item || item.Units != 10 || item.IXGoScriptObject() == batch.IXGoScriptObject() {
        t.Fatal("group did not receive a fresh script instance")
    }
    groups.XGoSetGroup("Queue",nil)
    if len(p.Group("Queue")) != 0 || *n != 10 { t.Fatal("clearing group changed the original") }
`
	}
	project, workFile := "main.plan", "Batch.task"
	if tc.wildcard || tc.sharedExt {
		project = "*.plan"
	}
	if tc.sharedExt {
		workFile = "Batch.plan"
	}
	files["gox.mod"] = "xgo 1.8.0\n\nproject " + project + " Plan example.org/host/planner" + extra + "\nclass " + embed + "*" + filepath.Ext(workFile) + " TaskBase\n"
	files["planner/planner.go"] = `package planner

const XGoPackage = true
type Plan struct{ Count int }
type TaskBase struct{ Units int }
` + decl + `
func (p *Plan) Add(n int) { p.Count += n; LastCount = p.Count }
func (p *Plan) Clear() { p.Count = 0 }
func (p *Plan) Counted() int { return p.Count }
func (w *TaskBase) Ready() bool { return w.Units > 0 }
func (w *TaskBase) Assign(n int) { w.Units = n; LastUnits = n }

var Starts, LastCount, LastUnits int
func XGot_Plan_Main(p interface{ MainEntry()` + projectMethods + ` }, jobs ...` + work + `) {
    Starts++
    p.MainEntry()
    for _, job := range jobs { job.Main() }
}
`
	files["host_test.go"] = `package host

import (
    "testing"
    "example.org/host/planner"
    "example.org/host/dynplanner"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
    "github.com/joeykchen/ixgo2/xgo"
    ` + runtimeImport + `
)

func TestProjectExtension(t *testing.T) {
    const pkg="example.org/stats/v2"
    spec:=xgo.ExtensionSpec{PackagePath:pkg,Declarations:"package stats\nfunc Units() int",
        Bindings:func() ixgo2.Bindings{return ixgo2.Bindings{pkg+".Units":func()int{return 9}}}}
    b:=NewBuilder()
    typed:=NewBuilderFor(func(p *ixgo2.Program)*ixgo2.Program{return p})
    if typed.Check==nil || b.Check==nil {t.Fatal("missing default entry checks")}
    if code,err:=typed.Compile(map[string][]byte{"Other.task":[]byte("n:=42")});err==nil||code!=nil{t.Fatal("missing entry")}
    if code,err:=typed.Compile(map[string][]byte{"main.xgo":[]byte("println 1")});err!=nil||code==nil{t.Fatal(err)}
    files:=map[string][]byte{"main.plan":[]byte("add stats.units()"), "` + workFile + `":[]byte("assign stats.units()")}
    run,err:=b.Compile(files,WithExtensions(spec))
    if err!=nil {t.Fatal(err)}
    if n,err:=run.RunMain();err!=nil || n!=0 || planner.LastCount!=9 || planner.LastUnits!=9 {t.Fatal(n,err,planner.LastCount,planner.LastUnits)}
    if _,err:=b.Compile(files);err==nil {t.Fatal("extension leaked into the builder")}
}

func TestProject(t *testing.T) {
    planner.Starts, planner.LastCount, planner.LastUnits = 0, 0, 0
    files := map[string][]byte{
        "main.plan": []byte("var (\n` + fields + `total int\n)\ntotal = ` + total + `\nadd total\nif counted() != total { panic(1) }\n` + update + `"),
        "` + workFile + `": []byte("var n int = 9\nn++\nassign n\n"),
    }
    if ProjectFile != "main.plan" || CheckEntry(files) != nil || CheckEntry(map[string][]byte{"` + workFile + `":nil}) == nil { t.Fatal("project entry") }
    if (CheckEntry(map[string][]byte{"Other.plan":nil})==nil)!=` + fmt.Sprint(tc.wildcard) + ` { t.Fatal("wildcard project entry") }
    if CheckEntry(map[string][]byte{"main.xgo":nil}) != nil || CheckEntry(map[string][]byte{"main.gop":nil}) != nil { t.Fatal("plain entry") }
    code, plan, err := NewHost().CompileProject(files)
    if err != nil { t.Fatal(err) }
    exec, err := NewBuilder().Compile(files)
    if err != nil { t.Fatal(err) }
    var initialized int
    var p *dynplanner.Plan
    p, err = ` + factory + `(exec,func(*ixgo2.Instance){initialized++})
    if err != nil || initialized != 1 { t.Fatal(err, initialized) }
    if len(plan.Works) != 1 || plan.Works[0].Name != "Batch" || plan.Works[0].MethodOnly { t.Fatal(plan) }
    batch := p.Original(plan.Works[0].Name)
    if batch == nil || p.Original("unknown") != nil {t.Fatal("invalid originals")}
    if planner.Starts != 0 { t.Fatal("factory launched the project") }
` + before + `
    p.Main()
    if planner.Starts != 1 || p.Count != 6 || batch.Units != 10 || batch.Owner() != p {
        t.Fatal("native entry did not run both classes", planner.Starts, p.Count, batch.Units)
    }
` + after + `
    // RunMain must start the real launcher and reenter script callbacks.
    planner.Starts, planner.LastCount, planner.LastUnits = 0, 0, 0
    if status, err := code.RunMain(); status != 0 || err != nil { t.Fatal(status, err) }
    if planner.Starts != 1 || planner.LastCount != 6 || planner.LastUnits != 10 {
        t.Fatal("RunMain failed to launch both classes", planner.Starts, planner.LastCount, planner.LastUnits)
    }
}
`
	testGeneratedHost(t, strings.TrimSpace("host "+flags), files)
}

func TestGeneratedServiceViews(t *testing.T) {
	testGeneratedHost(t, "host -runtime", map[string]string{
		"gox.mod": "xgo 1.8.0\nproject main.mix Mixer example.org/host/audio\nclass -embed *.track Track\n",
		"audio/mixer.go": `package audio
const XGoPackage = true
type Service interface{ Level() int }
type volume int
func (v volume) Level() int { return int(v) }
type Mixer struct { Music, Effects Service }
type Track struct{}
func (m *Mixer) Install() { m.Music, m.Effects = volume(3), volume(7) }
func (m *Mixer) Swap() { m.Music, m.Effects = m.Effects, m.Music }
func XGot_Mixer_Main(p interface{ MainEntry() }, tracks ...interface{ Main() }) { p.MainEntry() }
`,
		"scripts/main.mix": `install
music := Music
if music.Level() != 3 || Effects.Level() != 7 { panic("wrong service") }
swap
if music.Level() != 7 || Effects.Level() != 3 { panic("stale service") }
`,
		"host_test.go": `package host
import ("os"; "testing")
func TestServices(t *testing.T) {
    p, err := NewHost().CompileFS(os.DirFS("scripts"))
    if err != nil { t.Fatal(err) }
    i, err := p.New()
    if err != nil { t.Fatal(err) }
    if code, err := i.RunMain(); code != 0 || err != nil { t.Fatal(code,err) }
}
`,
	})
}

// Generate without a manifest, an existing bridge, or a working host import.
// Check also covers the bridge even when the other two outputs are current.
func TestClassPackageOutput(t *testing.T) {
	root := testModule(t, map[string]string{
		"go.mod":  "module example.org/app\n\ngo 1.26.0\n",
		"gox.mod": "xgo 1.8.0\nproject main.book Book example.org/app/author\nclass -embed *.page PageBase\n",
		"author/api.go": `package author
type Book struct{ Preview Preview }
func Count() int{return 1}
type Caption interface{ Text() string }
type Label struct{}
func (*Label) Text() string { return "title" }
func Find() Caption { return new(Label) }
func Reset(){}
type Preview interface{ Show() }
type PageBase struct{}
type Page interface{ Main(); Visit(func(Page)) }
type Writer interface{ MainEntry(); Close() }
func (*Book) Close(){}
func (*Book) Clear(){}
func (*Book) Label(string){}
func (*Book) Move(float64,float64){}
type Width int
func (*Book) Draw(Width){}
func (*Book) Pages(...int){}
func (*PageBase) Visit(fn func(Page)){}
func XGot_Book_Main(w Writer, pages ...Page){w.MainEntry()}
`,
		"author/title.go": `//ixgo:source
package author
func Title() string { return Find().Text() }
`,
	})
	t.Chdir(root)
	t.Setenv("GOPACKAGE", "caller")
	const host = "host/internal/hostgen"
	// A go:generate in a framework source file keeps its declaration hints.
	t.Setenv("GOFILE", "author/title.go")
	cmd := generatorCommand("host", "-o", host, "-classpkg", "dyn", "-classhooks=-")
	if err := cmd("-runtime", "-classpkg", host+"/runtime"); err == nil || !strings.Contains(err.Error(), "import cycle") {
		t.Fatalf("expected runtime class import cycle, got %v", err)
	}
	if err := cmd("-check"); !os.IsNotExist(err) {
		t.Fatalf("expected missing outputs, got %v", err)
	}
	for _, dir := range []string{"host", "dyn"} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("-check created %s: %v", dir, err)
		}
	}
	if err := cmd(); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-check"); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-check", "-pkg", "hostgen", "-o", host+"/api.zip"); err != nil {
		t.Fatalf("explicit archive and host directory disagree: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(host, "bindings_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	wantSource(t, src, "package hostgen", "example.org/app/dyn", "XgoNewBook", "XgoPageVisit", "resolvePeer(", "XgoPreviewShow", "XgoFind", "XgoLabelText")
	wantSource(t, src, "ixgo2.BindCommand(resolveProject, (*author.Book).Clear)", "ixgo2.BindCommandArg(resolveProject, (*author.Book).Label)", "ixgo2.BindCommand2(resolveProject, (*author.Book).Move)")
	generatedContract(t, b, "example.org/app/author.XgoBookClear")
	wantSource(t, src, "ixgo2.BindCommandArg(resolveProject, (*author.Book).Draw)", "resolveProject(f.Any(0)).Pages(ixgo2.HostSlice")
	rejectSource(t, src, "resolveProject(f.Any(0)).Draw(author.Width(")
	rejectSource(t, src, "XgoGroup", "XgoCloneInstance", "XgoScalar", "XgoBookClose", "XgoPageBaseVisit")
	// Multiple groups for the same package must share one set of
	// construction, registration and launch bindings.
	const config = "host/bindings.json"
	if err := os.WriteFile(config, []byte(`{"package":"hostgen","bindings":[
		{"path":"example.org/app/author","names":["Count","Find"],"source_files":["title.go"]},
		{"path":"example.org/app/author","names":["Reset"]}
	]}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cmd("-require", config, "-check"); err != nil {
		t.Fatal(err)
	}
	checkStaleOutput(t, "dyn/classes_gen.go", func() error { return cmd("-check") })
	// Only the inferred class package follows the output directory.
	other := generatorCommand("host", "-o", "other")
	if err := other("-pkg", "hostgen"); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile("other/bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(b), "package hostgen", "example.org/app/other/dynauthor", "XgoCloneInstance", "ixgo2.BindClasses(dynauthor.Model())")
	if err := other("-classpkg", "other/dynauthor", "-require", config, "-check"); err != nil {
		t.Fatalf("manifest package name must override the directory name: %v", err)
	}
	checkStaleOutput(t, "other/dynauthor/classes_gen.go", func() error { return other("-pkg", "hostgen", "-check") })
}

// A host can opt into a package and a single source file independently.
// A call in the shared source also requires the native result interface.
func TestHostHints(t *testing.T) {
	root := testModule(t, map[string]string{
		"go.mod":       "module example.org/notes\n\ngo 1.26.0\n",
		"gox.mod":      "xgo 1.8.0\nproject main.note Notebook example.org/notes example.org/notes/commands\nclass -embed *.page PageBase\n",
		"host/host.go": "package host",
		"api.go": `package notes
type Notebook struct{}
type PageBase struct{}
func XGot_Notebook_Main(n interface{ MainEntry() }, pages ...Page){ n.MainEntry() }
func (*PageBase) Number() int { return 1 }
func (*PageBase) Title() string { return "notes" }
func (*Notebook) pageCount() int { return 1 }
type Book interface{ pageCount() int }
func (*PageBase) Erase() {}
func (*PageBase) Mark() {}
func (*PageBase) Write__0(string) {}
func (*PageBase) Write__1(int) {}
func HostOnly() {}
func secret() int { return 1 }
type Caption interface{ Text() string }
type Label struct{}
func (*Label) Text() string { return "title" }
func Find() Caption { return new(Label) }
`,
		"page.go":             "package notes; type Page interface{ Main(); Number() int; Title() string }; func PageNumber(p Page) int { return p.Number() }",
		"package.go":          "package notes; func Reserved[T any](x T) T { return x }",
		"alias.go":            "package notes; func Alias[T any]() T { f := Find; return f().(any).(T) }",
		"selected.go":         `package notes; import "example.org/notes/extra"; func Twice[T any](x T, n int) int { return extra.Double(n) }`,
		"excluded.go":         `package notes; import "example.org/notes/commands"; func Denied[T any]() { commands.Internal() }`,
		"sibling.go":          `package notes; import "example.org/notes/internal/lib"; func Sibling[T any]() { lib.Unrelated() }`,
		"host/generate.go":    "package host\n//ixgo:package example.org/notes/extra\n//ixgo:source summary.go TypedLookup CountNotes\n//ixgo:exclude HostOnly Hidden XGot_Notebook_XGox_HostOnly\n",
		"lookup.go":           "package notes; func Lookup[T any]() T { return Find().(any).(T) }",
		"hidden.go":           "package notes; func Hidden[T any](v T) T { return v }",
		"private.go":          "package notes; func Private[T any]() int { return secret() }",
		"state.go":            "package notes; var state int; func State[T any]() int { state++; return state }",
		"init.go":             "package notes; func init(){}; func Other[T any](x T) T { return x }",
		"native.go":           "package notes; func Ordinary() {}; func Mixed[T any](x T) T { return x }",
		"invalid.go":          "package notes; import \"example.org/notes/internal/dep\"; func Unsafe[T any]() { dep.Use(nil) }",
		"internal/dep/api.go": "package dep; func Use(chan int) {}",
		"access.go": `package notes
var nativeCache bool
func init(){ nativeCache = true }
func Access(b Book) Caption { return Find() }
func XGot_Notebook_XGox_Caption[T any](b Book) T { return Access(b).(any).(T) }
func XGot_Notebook_XGox_Read[T any](b Book) T { return Access(b).(any).(T) }
func XGot_PageBase_XGox_Unrelated[T any](b Book) T { return Access(b).(any).(T) }
func XGot_Label_XGox_Unselected[T any](b Book) T { return Access(b).(any).(T) }
func XGot_Notebook_XGox_HostOnly[T any](b Book) T { return Access(b).(any).(T) }
func XGot_Notebook_XGox_Arbitrary[T any](b any) T { return b.(T) }
`,
		"unsupported.go": `package notes
func BadNative() {}
func XGot_Notebook_XGox_Unsupported[T any](b Book) int { return secret() }
`,
		"mixed.go": `package notes
import (
	tally "example.org/notes/internal/tally"
	"example.org/notes/internal/log"
)
var nativeStarted bool
func init() { nativeStarted = true }
func Record() { log.Record() }
func TypedLookup[T any]() T { return Find().(any).(T) }
func CountNotes(log int) int { return tally.Count(log) }
func Unselected[T any]() int { return 3 }
func XGot_Notebook_XGox_Unselected[T any](b Book) T { return Access(b).(any).(T) }
//go:noinline
func NativeOnly() {}
`,
		"dot.go":                  `package notes; import . "example.org/notes/internal/tally"; func Dot() int { return Count(1) }`,
		"blank.go":                `package notes; import _ "example.org/notes/internal/tally"; func Blank() {}`,
		"internal/tally/tally.go": "package tally; func Count(n int) int { return n + 1 }",
		"internal/log/log.go":     "package log; func Record() {}",
		"summary.go": `package notes
import "example.org/notes/internal/lib"
func Summary() int { return lib.Run(Find().Text()) }
func Bookmark(page interface{ Number() int }) {
	if marker, ok := page.(interface{ Mark() }); ok { marker.Mark() }
}
func OtherChecks(x any, y interface{ Name() string }) {
	_, _ = x.(interface{ Erase() })
	_, _ = y.(interface{ Erase() })
}
type Draft struct{ data []byte }
func NewDraft() Draft { return Draft{} }
func (d *Draft) CopyFrom(src *Draft) { *d = *src }
`,
		"values.go": `package notes
import impl "example.org/notes/internal/store"
type Buffer = impl.Buffer
func NewBuffer(n int) Buffer { return impl.NewBuffer(n) }
type Cell = impl.Box
func NewCell(v any) Cell { return impl.NewBox(v) }
func (*Notebook) LookupCell(i int) Cell { return NewCell(i) }
`,
		"internal/store/values.go": `package store
type Box struct { data any }
func NewBox(v any) Box {
	if b, ok := v.(Box); ok { return b }
	return Box{data: v}
}
func (b Box) Raw() any { return b.data }
func (b *Box) Set(v any) { if b != nil { *b = NewBox(v) } }
type Buffer struct{ data []int }
func NewBuffer(n int) Buffer { return Buffer{make([]int, n)} }
func (b *Buffer) InitFrom(src *Buffer) { b.data = append([]int(nil), src.data...) }
func (b *Buffer) Grow(v int) int { b.data = append(b.data, v); return len(b.data) }
func (b *Buffer) Len() int { return len(b.data) }
func (b *Buffer) Set(i, v int) { b.data[i] = v }
`,
		"ignored.go":              "//go:build ignore\n\npackage notes\n//ixgo:invalid\nfunc Ignored() {}",
		"other/skipped.go":        "package other; var n int; func Count[T any]() int { n++; return n }",
		"extra/api.go":            "package extra; func Double(n int) int { return 2*n }",
		"commands/api.go":         "package commands\nfunc Command() {}\n//ixgo:exclude\nfunc Internal() {}",
		"internal/lib/run.go":     "package lib; func Run(s string) int { return len(s) }",
		"internal/lib/other.go":   "package lib; func Unrelated() {}",
		"internal/lib/ignored.go": "//go:build ignore\n\npackage lib",
	})
	t.Chdir(filepath.Join(root, "host"))
	t.Setenv("GOFILE", "generate.go")
	cmd := generatorCommand("host", "-pkg", "host")
	if err := cmd("--", "./other", "./internal/lib/run.go"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFILE", "host.go")
	if err := cmd("-check", "-hints", "generate.go", "--", "./extra", "./other", "./internal/lib/run.go"); err != nil {
		t.Fatalf("explicit hints must override GOFILE: %v", err)
	}
	b, err := os.ReadFile("bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	wantSource(t, src, `"lookup.go":`, `"selected.go":`, "example.org/notes.Ordinary")
	wantSource(t, src, `"access.go":`, "func XGot_Notebook_XGox_Caption[", "func XGot_Notebook_XGox_Read[", "example.org/notes.XgoAccess")
	rejectSource(t, src, "nativeCache", "XGox_Unrelated", "XGox_Unselected", "XGox_HostOnly", "XGox_Arbitrary", "XGox_Unsupported")
	wantSource(t, src, `"mixed.go":`, "func TypedLookup[T any]", "return tally.Count(log)", "example.org/notes/internal/tally.Count", "example.org/notes.Record")
	rejectSource(t, src, "nativeStarted", "Unselected", "example.org/notes/internal/log", "example.org/notes.CountNotes")
	rejectSource(t, src, `"alias.go":`, `"skipped.go":`, `"excluded.go":`, `"sibling.go":`, `"page.go":`, "func Reserved[")
	rejectSource(t, src, `"private.go":`, `"state.go":`, `"init.go":`, `"native.go":`, `"invalid.go":`, `"hidden.go":`, "internal/dep")
	wantSource(t, src, "XgoNewNotebook", "XgoPageBaseNumber", "XgoPageBaseMark", "XgoFind", "XgoLabelText",
		`"summary.go":`, `"run.go":`, "example.org/notes/extra.Double", "example.org/notes/commands.Command")
	// Original type names identify aliased fields. This does not grant the
	// backing package, or any of its functions, to the script.
	wantSource(t, src, `"example.org/notes/internal/store.Box":`, `"example.org/notes/internal/store.Buffer":`)
	rejectSource(t, src, "HostOnly", "XgoPageBaseErase", "Ignored", "Unrelated", "example.org/notes/internal/lib.Run", "commands.Internal",
		`"example.org/notes/internal/store"`, "XgoCellSet", "XgoNewDraft", "XgoDraftCopyFrom")
	if strings.Count(src, "example.org/notes/internal/store") != 2 {
		t.Fatal("exposed extra implementation details of an aliased field")
	}
	// Replacing the slice requires writeback even when the method also
	// returns a result. Reading it and updating an element leave it intact.
	wantSource(t, strings.Join(strings.Fields(src), " "),
		`Interface: "Page", Names: []string{"XgoNative"}`,
		`Prefix: "XgoPageBase", Interface: "Page", Names: []string{"Number", "Title"}`, "XgoPageBaseWrite__0", "XgoPageBaseWrite__1",
		`Prefix: "XgoNotebook", Result: "Cell", Names: []string{"LookupCell"}`,
		"func NewCell(v any) Cell { return Cell{native: XgoRaw(v)} }",
		"func (p *Cell) Set(v any) { if p != nil { p.native = XgoRaw(v) } }",
		"XgoNewBuffer", "func (p *Buffer) XgoClone() { p.InitFrom(p) }",
		"XgoBufferInitFrom(p.XgoAddress(), a0.XgoAddress())",
		`ixgo2.NativeValueType{Prefix: "XgoBuffer", Methods: []ixgo2.NativeMethod{ {Name: "XgoNative"}, {Name: "Grow", Pointer: true, Writeback: true}, {Name: "Len", Pointer: true}, {Name: "Set", Pointer: true}, }}.Bind(ixgo2.WrappedType[notes.Buffer](nil, nil))`)
	rejectSource(t, src, "func (p *Notebook) LookupCell", "func (p Buffer) XgoNative", "func (p Cell) XgoNative", "func (p *Buffer) Grow", "func (p *Buffer) Len", "func (p *Buffer) Set")
	for _, tc := range []struct{ hint, want string }{
		{"Private", "undefined: secret"},
		{"State", "undefined: state"},
		{"NativeOnly", "compiler directive"},
		{"Dot", "dot import"},
		{"Blank", "side-effect import"},
		{"TypedLookup mixed.go", "whole file"},
		{"TypedLookup\n//ixgo:exclude TypedLookup", "excluded function TypedLookup"},
		{"Denied", "excluded function example.org/notes/commands.Internal"},
	} {
		if err := os.WriteFile("invalid.go", []byte("package host\n//ixgo:source "+tc.hint+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := cmd("-check", "-hints", "invalid.go"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("source %q: got %v, want %q", tc.hint, err, tc.want)
		}
	}
	if err := cmd("-check", "./internal/lib/ignored.go"); err == nil || !strings.Contains(err.Error(), "not a Go file for this target") {
		t.Fatalf("inactive file: %v", err)
	}
}

// The extension and its public declarations work without a framework archive.
func TestGeneratedExtension(t *testing.T) {
	testGeneratedHost(t, "ext -runtime example.org/host/ledger", map[string]string{
		// Keep the test offline. NativeStruct can use the anonymous Go type.
		"go.mod":            "replace github.com/goplus/reflectx => ./reflectx\n",
		"reflectx/go.mod":   "module github.com/goplus/reflectx\n\ngo 1.26.0\n",
		"reflectx/named.go": `package reflectx; import "reflect"; var NamedTypeOf func(string, string, reflect.Type) reflect.Type`,
		"ledger/ledger.go": `package ledger
import "errors"
const XGoPackage = true
var Closed = errors.New("closed")
const Fee uint32 = 2
type Amount = int
type Account struct { balance int }
func (a *Account) Add(amount int) { a.balance += amount }
func (a *Account) Balance() int { return a.balance }
func (*Account) Unsupported(chan int) {}
func Double(n Amount) Amount { return 2*n }
func Report(amount Amount, cb func(Amount)) { cb(amount) }
func XGot_Account_XGox_Watch[T any](a *Account, h func(T) error) { var v T; Watch_(a, v, h) }
func Watch_(a *Account, sample, handler any) {
	if handler == nil { a.balance++; return }
	if err := handler.(func(any) error)(sample); err != nil { panic(err) }
}
func Unsupported(chan int) {}
//ixgo:exclude
func Private() {}
`,
		"_script/entry_js_wasm.go": `package ledger
func Wrap[T any](n T) T { Observe_(n); return n }
`,
		"runtime/adapters.go":     "package runtime; var Seen any; func Observe_(v any) {Seen = v}",
		"_script/ignored_test.go": "package wrong",
		"_script/cgo.go":          "package wrong\nimport \"C\"",
		"_script/ignored.go":      "//go:build ignore\n\npackage wrong",
		"unrelated.go":            "package host; func Unrelated() {}",
		"runtime/runtime_test.go": `package runtime
import (
    "os"
    "testing"
    ixgo2 "github.com/joeykchen/ixgo2/runtime"
)
func TestRuntimeExtension(t *testing.T) {
    h,err:=ixgo2.NewHost(ixgo2.LoadOptions{},ixgo2.Bindings{"kept":true})
    if err!=nil{t.Fatal(err)}
    h.Extensions=[]ixgo2.ExtensionSpec{ExtensionSpec()}
    _,b,err:=h.Snapshot()
    if err!=nil{t.Fatal(err)}
    want,err:=os.ReadFile("../extension.id")
    if err!=nil || b[PackagePath]!=ixgo2.SourceFingerprint(want) || b[PackagePath+".Report"]==nil || b["kept"]!=true {t.Fatal(b,err)}
    if BindingContract(PackagePath+".Report")==0 {t.Fatal("missing extension revision")}
}
`,
		"host_test.go": `package host
import (
    "maps"
	"os"
	"testing"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"example.org/host/ledger"
	hostrt "example.org/host/runtime"
)
func TestRun(t *testing.T) {
	key := PackagePath+".Report"
	if id:=BindingContract(key); id==0 || id!=hostrt.BindingContract(key) {t.Fatal("extension adapter mismatch",id)}
	pair:=Extension()
	if pair.Source.PackagePath!=PackagePath || pair.Runtime.PackagePath!=PackagePath ||
		maps.Collect(pair.Runtime.Contracts)[key]!=BindingContract(key) || pair.Source.Declarations!=ExtensionSpec().Declarations {
		t.Fatal("generated pair does not describe the same extension")
	}
	base := xgo.Host{Bindings: ixgo2.Bindings{}}
	base.Frontend.Declarations = map[string]string{}
	h := base
	if err:=h.RegisterExtensions(ExtensionSpec()); err!=nil {t.Fatal(err)}
	if len(h.Bindings)==0 {t.Fatal("extension spec did not register")}
	atomic := base
	if err:=atomic.RegisterExtensions(ExtensionSpec(), ExtensionSpec()); err==nil || len(atomic.Bindings)!=0 || len(atomic.Frontend.Declarations)!=0 {t.Fatal("extension registration was not atomic",err)}
	if err:=h.RegisterExtensions(ExtensionSpec()); err==nil {t.Fatal("accepted duplicate extension")}
	id:=h.Bindings[PackagePath].(ixgo2.SourcePackage).Fingerprint()
	if err:=os.WriteFile("extension.id",[]byte(id),0600);err!=nil {t.Fatal(err)}
	if len(base.Bindings) != 0 || len(base.Frontend.Declarations) != 0 {t.Fatal("mutated base")}
	p, err := h.Compile(map[string][]byte{"entry.xgo": []byte(
		"package main\nimport \"example.org/host/ledger\"\n"+
		"type Entry struct { Amount int }\n"+
		"func Run() (int,error) { var a,b ledger.Account\n"+
		"ledger.Report(ledger.Double(20), func(v int){a.Add(v)}); fee:=ledger.Fee; var _ uint32=fee\n"+
		"b.watch Entry, nil\n"+
		"var h func(Entry) error; ledger.XGot_Account_XGox_Watch__0(&b, h)\n"+
		"b.watch Entry, e => { a.Add(int(fee)); return nil }\n"+
		"if b.Balance()!=2 { panic(\"expected two nil handlers\") }; return ledger.Wrap(a.Balance()),ledger.Closed }")})
	if err != nil {t.Fatal(err)}
	data, err := ixgo2.MarshalEntryPoints(p, "Run")
	if err != nil {t.Fatal(err)}
	_,extensions,err:=xgo.ProjectExtensions("", pair)
	if err!=nil{t.Fatal(err)}
	player:=ixgo2.Host{Entries:[]string{"Run"}}
player.Extensions=extensions
	_, manifest, err := player.Inspect(data)
	if err != nil {t.Fatal(err)}
	reloaded, err := player.Load(data, manifest)
	if err != nil {t.Fatal(err)}
	for _, program := range []*ixgo2.Program{p, reloaded} {
		hostrt.Seen = nil
		i, err := program.New()
		if err != nil {t.Fatal(err)}
		ret, err := i.CallOnce("Run")
		if err != nil || hostrt.Seen != 42 || ret.Results()[0].Int()!=42 || ret.Results()[1].Interface()!=ledger.Closed {t.Fatal(ret, err, hostrt.Seen)}
	}
	player.Contracts=map[string]uint64{key:BindingContract(key)+1}
	if _, err := player.Load(data, manifest); err == nil {t.Fatal("missed changed adapter")}
	for _, expr := range []string{"ledger.Private()", "ledger.Unsupported(nil)", "ledger.Unrelated()", "ledger.Observe_(0)", "new(ledger.Account).XgoNative()", "new(ledger.Account).Unsupported(nil)"} {
		if _, err := h.Compile(map[string][]byte{"invalid.xgo": []byte("import \"example.org/host/ledger\"\n" + expr)}); err == nil {
			t.Fatal("exposed private API",expr)
		}
	}
	spec:=ExtensionSpec()
	h.AddPackage(spec.PackagePath,spec.Declarations,spec.Bindings())
}
`,
	})
}

// A generic registration can be the only method on a selected receiver.
// The native helper need not follow any naming convention.
func TestExtensionCallbacks(t *testing.T) {
	dir := testModule(t, map[string]string{
		"go.mod": "module example.org/events\n\ngo 1.26.0\n",
		"events.go": `package events
const XGoPackage = true
type Bus struct{}
func Register(*Bus, any, any) {}
func XGot_Bus_XGox_Watch[E any](b *Bus, h func(E) (int, error)) {
	var sample E
	Register(b, sample, h)
}
func XGot_Bus_XGox_Notice[E any](b *Bus, h func(E)) { var v E; Register(b, v, h) }
func XGot_Bus_XGox_Wrong[E any](b *Bus, h func(E)) { var v E; Register(b, h, v) }
func XGot_Bus_XGox_Start[E any](b *Bus, h func(E)) { var v E; println(1); Register(b, v, h) }
type Skipped struct{}
func Add(*Skipped, any, any) {}
func XGot_Skipped_XGox_Fetch[E any](s *Skipped, h func(E) chan int) { var v E; Add(s, v, h) }
func XGot_Bus_XGox_Filter[E comparable](b *Bus, h func(E)) { var v E; Register(b, v, h) }
//ixgo:exclude
func XGot_Bus_XGox_OnlyNative[E any](b *Bus, h func(E)) { var v E; Register(b, v, h) }
`,
		"host/host.go": "package host",
	})
	out := filepath.Join(dir, "host/bindings_gen.go")
	cmd := generatorCommand("ext", "-dir", dir, "-pkg", "host", "-o", out, "example.org/events")
	generate := func(names ...string) string {
		t.Helper()
		if err := cmd(names...); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	src := generate()
	wantSource(t, src, "XGot_Bus_XGox_Watch__0", "func(T) (int, error)", "events.Register(", "XGot_Bus_XGox_Notice", "ixgo2.NativeStruct(")
	rejectSource(t, src, "_Wrong", "_Start", "_Filter", "_OnlyNative", "Skipped", "go:embed")
	if err := generatorCommand("ext", "-dir", dir, "-pkg", "host", "-o", out, "-check")("example.org/events", "Bus"); err != nil {
		t.Fatal(err)
	}
	rejectSource(t, generate("XGoPackage"), "XGot_", "NativeStruct", "reflectx")
	// A script declaration owns its entry, including the choice of overloads.
	script := filepath.Join(dir, "host/_script")
	if err := os.Mkdir(script, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(script, "custom.go"), []byte("package events; func XGot_Bus_XGox_Watch(){}"), 0644); err != nil {
		t.Fatal(err)
	}
	src = generate("Bus")
	wantSource(t, src, "func XGot_Bus_XGox_Watch()", "XGot_Bus_XGox_Notice")
	rejectSource(t, src, "XGot_Bus_XGox_Watch__0", "XgoBus_XGox_Watch")
	// Index script names before claiming a generated callback bridge.
	if err := os.WriteFile(filepath.Join(script, "clash.go"), []byte("package events; func XgoBus_XGox_Notice(){}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cmd("Bus"); err == nil || !strings.Contains(err.Error(), "generated symbol XgoBus_XGox_Notice already exists") {
		t.Fatalf("script bridge collision: %v", err)
	}
}
