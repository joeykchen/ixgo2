package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestObjectStorage(t *testing.T) {
	api := checkPackage(t, objectPath, `package catalog
	type Events interface{ Event() int }
	type Owner struct{}
	func (*Owner) Read() int
	type View struct{}
	func (*View) Read() int
	type Extra interface{ More() int }
	type Node struct{}
	func (*Node) Read() int
	`, nil)
	root := fstest.MapFS{"factory.go": {Data: []byte(`package host
	func NewOwner(names ...string) any { return 1 }
	func NewNode() any { return 2 }
	`)}}
	m := newManifest("host",
		packageBindings{Path: objectPath, Objects: map[string]objectBinding{
			"Owner": {Methods: []string{"Read"}, Storage: &objectStorage{
				Embed: "events", Init: "NewOwner", Shared: map[string]string{"Panel": "View"},
			}},
			"Node": {Methods: []string{"Read"}, Storage: &objectStorage{
				Embed: "events", Init: "NewNode", Attach: []attachField{{Name: "Ready", Type: "bool"}, {Name: "ID", Type: "int"}},
			}},
		}},
		// A separate group contributes storage dependencies and another
		// method on the same script type.
		packageBindings{Path: objectPath, Adapters: []string{"factory.go"}, Objects: map[string]objectBinding{
			"Events": {ScriptType: "events", Methods: []string{"Event"}},
			"View":   {Methods: []string{"Read"}, Storage: &objectStorage{}},
			"Extra":  {ScriptType: "Node", Methods: []string{"More"}},
		}},
	)
	g := newGenerator()
	if err := g.bind(m, testIndex(xgofront.Packages{objectPath: api}), root); err != nil {
		t.Fatal(err)
	}
	if _, err := g.source(m.Package, ""); err != nil {
		t.Fatal(err)
	}
	src := g.stubs[objectPath].String()
	if strings.Contains(src, "func (p *View) XgoAttach") {
		t.Fatal("shared view unexpectedly exposes a setter")
	}
	if strings.Contains(src, "type Owner struct") || strings.Contains(src, "func (p *Owner) Read(") ||
		!strings.Contains(src, "func (p *Node) More(") {
		t.Fatalf("expected native storage and a separate adapter for the second group:\n%s", src)
	}
	created := 0
	bindings := ixgo2.Bindings{
		objectPath:               ixgo2.SourcePackage{"package.go": src},
		objectPath + ".NewOwner": ixgo2.HostFunc[func(...string) any](func(f ixgo2.CallFrame) { created++; f.SetAny(0, 1) }),
		objectPath + ".NewNode":  ixgo2.HostFunc[func() any](func(f ixgo2.CallFrame) { created++; f.SetAny(0, 2) }),
	}
	read := ixgo2.HostFunc[func(any) int](func(f ixgo2.CallFrame) { f.SetInt(0, f.Any(0).(int)) })
	for _, name := range []string{"OwnerRead", "ViewRead", "NodeRead", "EventsEvent", "ExtraMore"} {
		bindings[objectPath+".Xgo"+name] = read
	}
	for name, h := range g.stubs[objectPath].handles {
		bindings[objectPath+"."+name] = *h
	}
	p := ixgotest.Compile(t, `import "example.org/catalog"
	func nilView() (ok bool) {
		defer func(){ ok = recover() != nil }()
		var v *catalog.View
		v.XgoNative()
		return
	}
	func run() bool {
		var o catalog.Owner
		if o.Read()!=1 || o.Event()!=1 || o.Panel.Read()!=1 { return false }
		o.XgoAttach(11)
		if o.Read()!=11 || o.Event()!=11 || o.Panel.Read()!=11 { return false }
		var n catalog.Node
		n.Ready, n.ID = true, 9
		if n.Read()!=2 || !n.Ready || n.ID!=9 || n.More()!=2 { return false }
		n.XgoAttach(22, false, 7)
		return n.Event()==22 && n.More()==22 && !n.Ready && n.ID==7 && nilView()
	}`, bindings)
	for _, prog := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, bindings)} {
		created = 0
		if !ixgotest.Run(t, prog, "run").Bool() || created != 2 {
			t.Fatalf("unexpected handle state, initialized %d times", created)
		}
	}
}

func TestInvalidObjectStorage(t *testing.T) {
	imports := objectImports(t)
	for _, tc := range []struct {
		storage objectStorage
		want    string
	}{
		{objectStorage{Init: "Missing"}, "initializer"},
		{objectStorage{Init: "Item"}, "initializer"},
		{objectStorage{Init: "create()"}, "initializer"},
		{objectStorage{Embed: "unknown"}, "handle type"},
		{objectStorage{Shared: map[string]string{"Child": "Item"}}, "handle type"},
		{objectStorage{Attach: []attachField{{Name: "Bad Field", Type: "int"}}}, "invalid field"},
		{objectStorage{Attach: []attachField{{Name: "Label", Type: "Unknown"}}}, "scalar attach"},
		{objectStorage{Attach: []attachField{{Name: "Send", Type: "int"}}}, "duplicate binding"},
		{objectStorage{Attach: []attachField{{Name: "native", Type: "bool"}}}, "duplicate binding"},
	} {
		m := newManifest("host", packageBindings{Path: objectPath, Objects: map[string]objectBinding{
			"Item": {Methods: []string{"Send"}, Storage: &tc.storage},
		}})
		if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("storage %+v: got %v, want %q", tc.storage, err, tc.want)
		}
	}
}

func TestValuePayloadAndStorage(t *testing.T) {
	const path = "example.org/inbox"
	// The import must remain visible even inside the generated getter.
	pkg := checkPackage(t, path, `package v
	type Envelope struct{ data any }
	func NewEnvelope(data any) Envelope
	func (Envelope) Data() any
	func (*Envelope) Set(any)
	func (*Envelope) Update(any)
	type Batch struct{ items []Envelope }
	func (*Batch) Read(int) Envelope
	func (*Batch) Take() Envelope
	func (*Batch) Last() (Envelope,bool)
	func (*Batch) CopyFrom(*Batch)
	type Inbox struct{}
	func Echo(Envelope) Envelope
	`, nil)
	imports := xgofront.Packages{path: pkg}
	g := newGenerator()
	m := newManifest("host", packageBindings{Path: path, Auto: true, Objects: map[string]objectBinding{
		"Envelope": {Value: true, Payload: "Data", Watch: true, Mutating: []string{"Update"}},
		"Batch":    {Value: true, Watch: true, Clone: "CopyFrom", Mutating: []string{"Take"}},
		"Inbox":    {Value: true},
	}})
	if err := g.emitScalarPointer(pkg); err != nil {
		t.Fatal(err)
	}
	if err := g.bind(m, testIndex(imports), nil); err != nil {
		t.Fatal(err)
	}
	src, err := g.source(m.Package, "")
	if err != nil {
		t.Fatal(err)
	}
	checkAdapterSource(t, src, imports)
	s := strings.Join(strings.Fields(string(src)), " ")
	wantSource(t, s,
		"func NewEnvelope(v any) Envelope { return Envelope{native: XgoData(v)} }",
		"if p != nil { p.native = XgoData(v) }",
		"return XgoScalar(&p.native)",
		"return XgoWatchBatch(&p.native)",
		"ixgo2.WatchValue[v.Batch](f, 0)",
		"ixgenNative[v.Batch]",
		"ixgenNative[v.Inbox]",
		"f.SetAny(0, v.NewEnvelope(f.Any(0)))",
		"p.CopyFrom(p)",
		"XgoBatchCopyFrom(p.XgoAddress(), a0.XgoAddress())",
		"return Envelope{native: XgoBatchRead(p.native, a0)}",
		"return ixgenPack1(recv.Read(v))",
		"recv.Update(a1); return ixgenPack1(recv)",
		"r0 := recv.Take() f.SetAny(0, ixgenPack1(r0)) f.SetAny(1, recv)",
		"r0, xgoNext := XgoBatchTake(p.native) p.native = xgoNext return XgoWrapEnvelope(r0)",
		"if _, nested := ixgenPayload.(v.Envelope); nested { return ixgenValue }",
	)
	if strings.Count(s, `"example.org/inbox.XgoScalar"`) != 1 || strings.Contains(s, "XgoEnvelopeSet") {
		t.Fatalf("redundant host adapters: %s", src)
	}
}

func TestInvalidValueStorage(t *testing.T) {
	const path = "example.org/items"
	pkg := checkPackage(t, path, `package items
	type Item struct{ data any }
	func (Item) Data() any
	func (Item) Count() int
	func (*Item) Reset()
	`, nil)
	for _, tc := range []struct {
		obj  objectBinding
		want string
	}{
		{objectBinding{Watch: true}, "require value"},
		{objectBinding{Value: true, Watch: true, Resolve: "itemOf"}, "watch requires"},
		{objectBinding{Value: true, Payload: "Data", Resolve: "itemOf"}, "already supplies"},
		{objectBinding{Value: true, Payload: "Unknown"}, "selected getter"},
		{objectBinding{Value: true, Payload: "Count"}, "payload getter"},
		{objectBinding{Value: true, Payload: "Data"}, "payload constructor"},
		{objectBinding{Value: true, Clone: "Unknown"}, "selected method"},
		{objectBinding{Value: true, Clone: "Reset"}, "clone method"},
	} {
		m := newManifest("host", packageBindings{Path: path, Auto: true, Objects: map[string]objectBinding{"Item": tc.obj}})
		if _, err := m.generateBindings(xgofront.Packages{path: pkg}, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("binding %+v: got %v, want %q", tc.obj, err, tc.want)
		}
	}
}
