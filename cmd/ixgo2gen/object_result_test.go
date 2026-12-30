package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects"
	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

//go:generate go run . api -require testdata/objects/bindings.json -o testdata/objects/bindings_gen.go

func TestGeneratedObjectPackage(t *testing.T) {
	const dir = "testdata/objects/"
	m, err := readManifest(dir + "bindings.json")
	if err != nil {
		t.Fatal(err)
	}
	path := m.Bindings[0].Path
	src, err := os.ReadFile(dir + "api/api.go")
	if err != nil {
		t.Fatal(err)
	}
	pkg := checkPackage(t, path, string(src), nil)
	imports := xgofront.Packages{path: pkg}
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(dir + "bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("stale object fixture, run go generate ./cmd/ixgo2gen")
	}
	m.archive = "api.zip"
	key := path + ".XgoValueBatch"
	full, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := newGenerator()
	g.image.Hosts = map[string]bool{key: true}
	trimmed, err := g.generateBindings(m, testIndex(imports), nil)
	if err != nil {
		t.Fatal(err)
	}
	if generatedContract(t, full, key) != generatedContract(t, trimmed, key) {
		t.Fatal("trimming changed the native getter contract")
	}
}

func TestObjectRoundTrip(t *testing.T) {
	const script = `import "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
var item api.Item
func Check(h any) string {
 item.XgoAttach(h)
 p:=api.Identity(&item)
 if p!=&item || p.Self()!=p || api.Choose(p,1)!=p.AsNamed() {return "identity"}
 if api.Identity(nil)!=nil || api.Choose(p,0)!=nil || api.Read(nil)!="nil" {return "nil"}
 typed:=api.Choose(nil,1)
 if typed==nil || typed.(*api.Item)!=nil || api.Read(typed)!="typed nil" {return "typed nil"}
 n:=api.Choose(p,2)
 if n.Name()!="other" || api.Read(n)!="other" || api.Read(p)!="item" {return "dispatch"}
 code,self,iface:=p.Select(42,3)
 if code!=42 || self!=p || iface!=p {return "multi handle"}
 last:=api.LastCode
 if last()!=-1 || last([]int{}...)!=-2 {return "nil or empty variadic"}
 if last(3,4)!=4 || api.LastCode([]int{1,65538}...)!=2 {return "mapped variadic"}
 _,absent,nilIface:=p.Select()
 if absent!=nil || nilIface==nil || nilIface.(*api.Item)!=nil {return "typed nil in tuple"}
 labels,err:=api.Labels(p,"a","b")
 if err!=nil || len(labels)!=2 || labels[1]!="b" {return "variadic"}
 labels,err=api.Labels(nil)
 if err==nil || err.Error()!="missing item" || labels!=nil {return "tuple error"}
 if !p.Transform(func(a [2]int,m map[string]int)(map[string]int,[2]int){
    a[0]++
    if m!=nil{m["x"]++}
    return m,a
 }) {return "map and array callback"}
 if !p.Same(p.AsNamed()) || p.Same(n) || n.Pass(p)!=p || n.Pass(nil)!=nil {return "interface args"}
 if api.Size(nil)!=-1 || api.Size(p)+1!=p.Add(1) {return "input only"}
 return ""
}
func Unsupported() { api.Choose(&item,3) }
`
	p := ixgotest.Compile(t, script, objects.Bindings())
	q := ixgotest.Rebind(t, p, objects.Bindings())
	var a, b api.Item
	for _, program := range []*ixgo2.Program{p, p, q} {
		instance := ixgotest.New(t, program)
		check := ixgotest.Bind(t, instance, "Check")
		for _, h := range []*api.Item{&a, &b, &a} {
			v, err := check.Call(ixgo2.Any(h))
			if err != nil || v.Text() != "" {
				t.Fatalf("round trip: %v, %v", v, err)
			}
		}
		bad := ixgotest.Bind(t, instance, "Unsupported")
		if _, err := bad.Call(); err == nil || !strings.Contains(err.Error(), "unbound implementation") {
			t.Fatalf("unbound result: %v", err)
		}
	}
	if a.N != 6 || b.N != 3 {
		t.Fatalf("updates: %v %v", a, b)
	}
}

func TestHandleResultGrants(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub
 type Entry struct{}
 type Named interface {Name() string}
 func (*Entry) Name() string
 func (*Entry) Reset()
 func Get() *Entry
 func Find() Named
 func Again() (Named, Named)
 func ByValue() Entry
 func Pair() (*Entry,bool)
 `, nil)
	imports := xgofront.Packages{path: pkg}
	for _, test := range []struct {
		name, handle string
		obj          objectBinding
		want         string
	}{
		{"Get", "*Entry", objectBinding{}, "direct object binding"},
		{"Get", "*Entry", objectBinding{Methods: []string{"Name"}, Resolve: "unwrap"}, "direct object binding"},
		{"Find", "Named", objectBinding{}, "no direct object binding"},
		{"Find", "Named", objectBinding{Methods: []string{"Reset"}}, "requires Entry.Name"},
		{"Pair", "*Entry", objectBinding{}, "direct object binding"},
	} {
		group := packageBindings{Path: path, Names: []string{test.name}, Handles: []string{test.handle}}
		if test.obj.Methods != nil {
			group.Objects = map[string]objectBinding{"Entry": test.obj}
		}
		m := newManifest("host", group)
		if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %v, want %q", test.name, err, test.want)
		}
	}

	// HandleMethods declares Named before Find needs its first result wrapper.
	first := packageBindings{Path: path, Names: []string{"Find"},
		Objects: map[string]objectBinding{"Entry": {Interface: "Named", HandleMethods: []string{"Name"}}}}
	again := packageBindings{Path: path, Names: []string{"Again"}, Handles: []string{"Named"}}
	src, err := newManifest("host", first, again).generateBindings(imports, nil)
	if err != nil || bytes.Count(src, []byte("func ixgenWrapNamed(")) != 1 {
		t.Fatalf("expected one shared Named wrapper, got %v\n%s", err, src)
	}
	value := packageBindings{Path: path, Names: []string{"ByValue"}, Handles: []string{"Entry"}}
	if _, err := newManifest("host", first, value).generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "got Entry") {
		t.Fatalf("expected a rejected Entry value after wrapping *Entry, got %v", err)
	}
}

// Add Item ahead of Other in the host's list of implementations, then
// dispatch through the original script's interface after reloading the image.
func TestObjectImageWithNewImplementation(t *testing.T) {
	const path = "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/objects/api"
	pkg := checkPackage(t, path, `package api
 type Item struct{}
 type Named interface { Name() string }
 type Other struct{}
 func (*Other) Name() string
 func Choose(p *Item, mode int) Named
 `, nil)
	g := newGenerator()
	m := newManifest("",
		packageBindings{Path: path, Names: []string{"Choose"}, Handles: []string{"*Item", "Named"}},
		packageBindings{Path: path, Objects: map[string]objectBinding{"Other": {Methods: []string{"Name"}}}},
	)
	if err := g.bind(m, testIndex(xgofront.Packages{path: pkg}), nil); err != nil {
		t.Fatal(err)
	}
	stub := g.stubs[path]
	stub.finishObjects()
	old := objects.Bindings()
	old[path] = ixgo2.SourcePackage{"package.go": stub.String()}
	for name, h := range stub.handles {
		old[path+"."+name] = *h
	}
	p := ixgotest.Compile(t, `import "`+path+`"
 func main() { if api.Choose(nil,2).Name()!="other" {panic("wrong dynamic type")} }`, old)
	ixgotest.Run(t, ixgotest.Rebind(t, p, objects.Bindings()), "main")
}

func TestWildcardRequiresAllResultImplementations(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub
		type Named interface { Name() string }
		type Entry struct{}
		type Other struct{}
		func (*Entry) Name() string
		func (*Other) Name() string
		func (*Other) Reset()
		func Find() Named
		func Read(Named) string
	`, nil)
	group := packageBindings{
		Path: path, Names: []string{"*"}, Handles: []string{"Named"}, SkipUnsupported: true,
		Objects: map[string]objectBinding{
			"Entry": {Methods: []string{"Name"}},
			"Other": {Methods: []string{"Reset"}},
		},
	}
	m := newManifest("host", group)
	imports := xgofront.Packages{path: pkg}
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "func Read(a0 Named) string")
	rejectSource(t, string(src), "XgoFind", "XgoNamedKind")

	m.Bindings[0].Names = []string{"Find", "R*"}
	if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "requires Other.Name") {
		t.Fatalf("explicit binding: %v", err)
	}
}

func TestWildcardMethodDependencies(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub
		type Named interface { Name() chan int }
		type Searcher interface { Find() Named }
        type Agency struct{}
        type Catalog struct{}
		type Item struct{}
		func (*Agency) Search() Searcher
        func (*Catalog) Find() Named
		func (*Item) Name() chan int
		func (*Item) Reset()
		func Read(Named, Searcher) string
	`, nil)
	auto := objectBinding{Methods: []string{"*"}, SkipUnsupported: true}
	catalog := packageBindings{
		Path: path, Names: []string{"Read"}, Handles: []string{"Named", "Searcher"},
		Objects: map[string]objectBinding{"Catalog": auto, "Agency": auto},
	}
	item := packageBindings{
		Path: path, Objects: map[string]objectBinding{"Item": auto},
	}
	merged := catalog
	merged.Objects = map[string]objectBinding{"Agency": auto, "Catalog": auto, "Item": auto}
	for _, groups := range [][]packageBindings{{catalog, item}, {item, catalog}, {merged}} {
		m := newManifest("host", groups...)
		src, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, string(src), "func Read(a0 Named, a1 Searcher) string", `Prefix: "XgoItem", Names: []string{"Reset"}`)
		rejectSource(t, string(src), "XgoAgencySearch", "XgoCatalogFind", "XgoNamedKind", "XgoSearcherKind")
	}
}

func TestSourceMethodResult(t *testing.T) {
	const path = objectPathAPI
	pkg := checkPackage(t, path, `package hub
		type Named interface { Name() string }
		type Item struct{}
		func (*Item) Name() string
		func Find() Named
	`, nil)
	m := newManifest("host", packageBindings{
		Path: path, Auto: true, Sources: []string{"custom.go"}, Handles: []string{"Named"},
		Objects: map[string]objectBinding{"Item": {}},
	})
	const custom = `package hub
		import labels "example.org/text"
		func (*Item) Name() labels.Label { return "custom" }
	`
	g := newGenerator()
	if err := g.bind(m, testIndex(xgofront.Packages{path: pkg}), fstest.MapFS{"custom.go": {Data: []byte(custom)}}); err != nil {
		t.Fatal(err)
	}
	stub := g.stubs[path]
	// The generated file already uses a different alias for the same package.
	stub.importPkg("text", "example.org/text")
	stub.finishObjects()
	hosts := ixgo2.Bindings{
		path:                    ixgo2.SourcePackage{"package.go": stub.String(), "custom.go": custom},
		path + ".Item":          *stub.handles["Item"],
		"example.org/text":      ixgo2.SourcePackage{"text.go": "package text; type Label string"},
		path + ".XgoHandleItem": ixgo2.HostHandle[api.Item](),
		path + ".XgoNamedKind":  ixgo2.HostFunc[func(any) string](func(f ixgo2.CallFrame) { f.SetString(0, "Item") }),
		path + ".XgoFind":       ixgo2.HostFunc[func() any](func(f ixgo2.CallFrame) { f.SetAny(0, 42) }),
	}
	p := ixgotest.Compile(t, `import "`+path+`"
		func main() { if hub.Find().Name() != "custom" { panic("missing source method") } }`, hosts)
	ixgotest.Run(t, ixgotest.Rebind(t, p, hosts), "main")
}

func TestScriptWrapperConflicts(t *testing.T) {
	const path = "example.org/hub"
	imports := xgofront.Packages{path: checkPackage(t, path, `package hub
		type Entry struct{}
		func (Entry) Read() int
		type View interface{ Read() int }
		func Find() View
		func Use(View)
		type Item struct{}
		func (Item) Write()
	`, nil)}
	reject := func(want string, groups ...packageBindings) {
		t.Helper()
		out, err := newManifest("host", groups...).generateBindings(imports, nil)
		if len(out) != 0 || err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), want) {
			t.Errorf("expected %q, got %d bytes, %v", want, len(out), err)
		}
	}
	read := objectBinding{Methods: []string{"Read"}}
	item := objectBinding{Value: true, ScriptType: "Entry", Methods: []string{"Write"}}
	entry := packageBindings{Path: path, Objects: map[string]objectBinding{"Entry": read}}
	value := packageBindings{Path: path, Objects: map[string]objectBinding{"Item": item}}
	find := packageBindings{Path: path, Names: []string{"Find"}, Handles: []string{"View"}}
	reject("returning *Entry", find, entry, value)
	find.Objects = map[string]objectBinding{"Entry": read, "Item": item}
	reject("value Item", find)
	read.Value = true
	reject("script type Entry", value, packageBindings{Path: path, Objects: map[string]objectBinding{"Entry": read}})
	use := packageBindings{Path: path, Names: []string{"Use"}, Handles: []string{"View"}}
	item.ScriptType = "View"
	reject("cannot provide View", use, packageBindings{Path: path, Objects: map[string]objectBinding{"Item": item}})
	use.Objects = map[string]objectBinding{"View": {Methods: []string{"Read"}}}
	reject("input interface", use)
	// Entry implements View by value.
	read.ScriptType = "View"
	use.Objects = map[string]objectBinding{"Entry": read}
	if _, err := newManifest("host", use).generateBindings(imports, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSplitReceiverGrants(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub
		type Hub struct{}
		type Named interface {Name() string}
		func (*Hub) Name() string
		func Find() (*Hub,Named)
		func XGot_Hub_Main(root interface{MainEntry()})
	`, nil)
	objects := packageBindings{Path: path, Objects: map[string]objectBinding{"Hub": {Methods: []string{"N*"}}}}
	for _, names := range []packageBindings{
		{Path: path, Names: []string{"Find"}, Handles: []string{"*Hub", "Named"}},
		{Path: path, Names: []string{"XGot_Hub_Main"}},
	} {
		for _, groups := range [][]packageBindings{{names, objects}, {objects, names}} {
			m := newManifest("host", groups...)
			src, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
			if err != nil {
				t.Error(err)
				continue
			}
			if strings.Count(string(src), `"example.org/hub.Hub": ixgo2.NativeHandle`) != 1 {
				t.Errorf("missing or duplicate receiver:\n%s", src)
			}
			if names.Handles != nil {
				wantSource(t, string(src), `Prefix: "XgoHub", Interface: "Named", Names: []string{"Name"}`, "case *hub.Hub:")
				rejectSource(t, string(src), "type Named interface")
			} else {
				wantSource(t, string(src), `Prefix: "XgoHub", Names: []string{"Name"}`)
			}
			if objects.Objects["Hub"].Methods[0] != "N*" {
				t.Fatal("modified manifest")
			}
		}
	}
}

// Empty records are real public results but occupy no private output slots.
// The writeback of a mutating receiver follows the last flattened field.
func TestMutatingRecordResults(t *testing.T) {
	const path = "example.org/log"
	pkg := checkPackage(t, path, `package log
	type Cursor struct{ n int }
	type Stamp struct{}
	type Span struct{Lo,Hi int}
	func (*Cursor) Mark() Stamp
	func (*Cursor) Next() (Stamp, Span, bool)
	func StampNow() Stamp
	`, nil)
	m := newManifest("host", packageBindings{
		Path: path, Names: []string{"StampNow"}, Records: []string{"Stamp", "Span"},
		Objects: map[string]objectBinding{"Cursor": {Value: true, Methods: []string{"Mark", "Next"}, Mutating: []string{"*"}}},
	})
	imports := xgofront.Packages{path: pkg}
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkAdapterSource(t, src, imports)
	s := strings.Join(strings.Fields(string(src)), " ")
	wantSource(t, s,
		"p.native = XgoCursorMark(p.native); return Stamp{}",
		"r1_0, r1_1, r2, xgoNext := XgoCursorNext(p.native) p.native = xgoNext return Stamp{}, Span{r1_0, r1_1}, r2",
		"_, r1, r2 := recv.Next() f.SetInt(0, r1.Lo) f.SetInt(1, r1.Hi) f.SetBool(2, r2) f.SetAny(3, recv)",
	)
}
