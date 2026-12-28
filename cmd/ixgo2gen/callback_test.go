package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestObjectCallbacks(t *testing.T) {
	const path = "example.org/hub"
	const events = path + "/internal/events"
	imports := xgofront.Packages{}
	imports[events] = checkPackage(t, events, `package events
type Code int64
type Handler func(Code) Code
type Sink interface {
    Filter([]Code, Handler)
    Match(Code, func(Code) Code) Code
}`, nil)
	imports[path] = checkPackage(t, path, `package hub
import "example.org/hub/internal/events"
type Code = events.Code
type Sink = events.Sink
type Node struct{}
type NodeAlias = Node
type Generic[T any] = interface{ Filter(T) }
func (*Node) Reset(func() bool, func())`, imports)
	var diag strings.Builder
	discovered, err := discoverManifest("host", imports, []string{path}, nil, true, &diag)
	if err != nil {
		t.Fatal(err)
	}
	objects := discovered.Bindings[0].Objects
	if len(objects) != 2 || strings.Join(objects["Sink"].Methods, ",") != "Filter,Match" || !strings.Contains(diag.String(), "non-generic") {
		t.Fatalf("discovered %+v, skipped %s", objects, diag.String())
	}
	if _, err := discovered.generateBindings(imports, nil); err != nil {
		t.Fatal(err)
	}
	group := packageBindings{Path: path, Scalars: map[string]string{"Code": "int"}, Objects: map[string]objectBinding{
		"Node": {Methods: []string{"Reset"}},
		"Sink": {ScriptType: "Node", Methods: []string{"Filter", "Match"}, Symbols: map[string]string{"Filter": "ExistingFilter"}},
	}}
	src, err := newManifest("host", group).generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, events) || strings.Count(s, "ixgo2.NativeHandle{") != 1 || strings.Count(s, "func ixgenCallback") != 1 {
		t.Fatalf("unexpected exported types or duplicate callbacks:\n%s", s)
	}
	wantSource(t, s,
		`"example.org/hub.Node": ixgo2.NativeHandle`, `Prefix: "Existing", Names: []string{"Filter"}`,
		`Prefix: "XgoSink", Names: []string{"Match"}`, "func(any, int, func(int) int) int]",
		"ixgenHandle[hub.Sink]", "func(any, []int, func(int) int)", "func(any, func() bool, func())",
		"Reset(f.Condition(1), f.Action(2))",
		"ixgo2.Int(int(a0))", "return hub.Code(out[0].Int())", "if src == nil", "dst[i] = hub.Code(v)", "hub.Code(f.Int(1))",
	)
	rejectSource(t, s, "type Node struct", "func (p *Node) Filter(", "func (p *Node) Match(")
}

func TestObjectCallbackGrants(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub
type Node struct{}
func (*Node) Reset(func())
func (*Node) Other(func())
func (*Node) Nested(func(func()))
type Sink interface { Reset(func()) }`, nil)
	for _, test := range []struct {
		grant objectBinding
		err   string
	}{
		{objectBinding{Methods: []string{"Nested"}}, "unsupported argument"},
		{objectBinding{Methods: []string{"Reset"}, ScriptType: "a.b"}, "script_type"},
		{objectBinding{Methods: []string{"Reset"}, ScriptType: "Sink"}, "duplicate binding"},
		{objectBinding{Methods: []string{"Reset"}, Symbols: map[string]string{"Other": "Known"}}, "invalid symbol"},
		{objectBinding{Methods: []string{"Reset"}, Symbols: map[string]string{"Reset": "Bad()"}}, "invalid symbol"},
		{objectBinding{Methods: []string{"Reset", "Other"}, Symbols: map[string]string{"Reset": "Known", "Other": "Known"}}, "duplicate binding"},
	} {
		group := packageBindings{Path: path, Objects: map[string]objectBinding{"Node": test.grant, "Sink": {Methods: []string{"Reset"}}}}
		m := newManifest("host", group)
		if _, err := m.generateBindings(xgofront.Packages{path: pkg}, nil); err == nil || !strings.Contains(err.Error(), test.err) {
			t.Errorf("%+v: got %v, want %s", test.grant, err, test.err)
		}
	}
}

func TestGeneratedListeners(t *testing.T) {
	const path = "example.org/events"
	pkg := checkPackage(t, path, `package events
type Key int64
type Feed interface {
	Key(func(Key))
	Message(func(string,any))
	Data(func([]int, map[string]int))
	Variadic(func(...int))
	Many(func(int,int,int))
}`, nil)
	m := newManifest("host", packageBindings{Path: path, Scalars: map[string]string{"Key": "int"},
		Objects: map[string]objectBinding{"Feed": {Methods: []string{"*"}}}})
	out, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(out),
		"Key(ixgo2.HostListener(f, 1, func(a0 events.Key) ixgo2.Value { return ixgo2.Int(int(a0)) }))",
		"Message(ixgo2.HostListener2(f, 1, ixgo2.String, ixgo2.Any))",
		"Data(ixgo2.HostListener2(f, 1, ixgo2.SliceValue[int], ixgo2.MapValue[string, int]))",
		"Variadic(ixgenCallback", "Many(ixgenCallback")
}

func TestCallbackInputs(t *testing.T) {
	const path = "example.org/streams"
	imports := xgofront.Packages{path: checkPackage(t, path, `package streams
type Peer interface{ ID() string }
type Update func(string, Peer, ...int) bool
type Feed interface { Watch(Update); Listen(Update) }
type Source interface { Watch(Update) }`, nil)}
	root := fstest.MapFS{"api.go": {Data: []byte("package streams; type Peer interface{ ID() string }")}}
	feed := packageBindings{Path: path, Sources: []string{"api.go"}, CallbackInputs: map[string]string{"Peer": "lookup"},
		Objects: map[string]objectBinding{"Feed": {Methods: []string{"Watch", "Listen"}}}}
	other := packageBindings{Path: path, CallbackInputs: map[string]string{"Peer": "lookupOther"},
		Objects: map[string]objectBinding{"Source": {Methods: []string{"Watch"}}}}
	host := newManifest("host", feed, other)
	host.archive = "api.zip"
	src, err := host.generateBindings(imports, root)
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	wantSource(t, text,
		"Watch(a0 func(string, Peer, ...int) bool)", "Listen(a0 func(string, Peer, ...int) bool)",
		"func(any, func(string, any, ...int) bool)",
		"ixgo2.Any(lookup(a1))", "ixgo2.Any(lookupOther(a1))", "var v1 Peer", "if a1 != nil", "v1 = a1.(Peer)", "return fn(a0, v1, a2...)",
	)
	if strings.Count(text, "if fn == nil") != 2 || strings.Count(text, "if call == nil") != 2 {
		t.Fatalf("unexpected callback adapters:\n%s", text)
	}
	// The public callback type is unchanged, only its handle resolver differs.
	feedKey := path + ".XgoFeedWatch"
	feed.CallbackInputs["Peer"] = "resolvePeer"
	changed, err := host.generateBindings(imports, root)
	if err != nil {
		t.Fatal(err)
	}
	if generatedContract(t, src, feedKey) == generatedContract(t, changed, feedKey) {
		t.Fatal("callback resolver missing from the adapter contract")
	}
	for _, input := range []map[string]string{
		{"Peer": "lookup()"}, {"Peer": "a1"}, {"Peer": "call"}, {"Peer": "lookup", "Unused": "unused"}, {"Peer": ""},
	} {
		feed.CallbackInputs = input
		if _, err := newManifest("host", feed).generateBindings(imports, root); err == nil {
			t.Errorf("accepted invalid callback inputs %q", input)
		}
	}
}

func TestGeneratedHandleInterface(t *testing.T) {
	const path = "example.org/doc"
	pkg := checkPackage(t, path, `package doc
type Index int64
type Document interface { Read(Index) string; Edit(); HostOnly() }
type File struct{}
func (*File) Read(Index) string
func (*File) Edit()
type Events interface { Select(func(Document)); Pair(func(Document, Document)) }
func Copy(Document)
`, nil)
	// Events is emitted first. The script declaration must already be
	// available to callbacks even though File's adapters come later.
	render := func(methods, functions []string) (string, error) {
		group := packageBindings{Path: path, Names: functions, Scalars: map[string]string{"Index": "int"},
			CallbackInputs: map[string]string{"Document": "lookup"},
			Objects: map[string]objectBinding{
				"Events": {Methods: []string{"Select", "Pair"}},
				"File":   {Interface: "Document", Exclude: []string{"HostOnly"}, HandleMethods: methods},
			}}
		src, err := newManifest("host", group).generateBindings(xgofront.Packages{path: pkg}, nil)
		return string(src), err
	}
	for _, functions := range [][]string{nil, {"Copy"}} {
		text, err := render([]string{"Re*"}, functions)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, text, `Interface: "Document", Names: []string{"XgoNative"}`, `Interface: "Document", Names: []string{"Read"}`,
			`Inputs: []string{"Document"}, Names: []string{"Pair", "Select"}`, "ixgo2.Any(lookup(a0))", "ixgo2.Any(lookup(a1))")
		rejectSource(t, text, "func ixgenCallback", "func (p *Events)")
		if functions != nil && !strings.Contains(text, "func Copy(a0 Document)") {
			t.Fatal("missing handle argument")
		}
	}
	for _, bad := range [][]string{{}, {"HostOnly"}, {"Read", "Re*"}, {"Missing*"}} {
		if _, err := render(bad, nil); err == nil {
			t.Errorf("accepted invalid handle_methods %v", bad)
		}
	}
}

func TestRecursiveHandleGrants(t *testing.T) {
	const path = "example.org/graph"
	pkg := checkPackage(t, path, `package graph
type Leaf interface { Read(...int) }
type LeafImpl struct{}
func (*LeafImpl) Read(...int)
type Node interface { Join(Node); Link(Leaf) }
type Vertex struct{}
func (*Vertex) Join(Node)
func (*Vertex) Link(Leaf)
type Watcher struct{}
func (*Watcher) Look(Node)
`, nil)
	render := func(methods ...string) string {
		t.Helper()
		group := packageBindings{Path: path, Objects: map[string]objectBinding{
			"LeafImpl": {Interface: "Leaf", HandleMethods: []string{"Read"}},
			"Vertex":   {Interface: "Node", HandleMethods: methods},
			"Watcher":  {Methods: []string{"Look"}},
		}}
		src, err := newManifest("host", group).generateBindings(xgofront.Packages{path: pkg}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	// A narrow recursive grant can be referenced before its implementation.
	s := render("Join")
	wantSource(t, s, `Interface: "Node", Names: []string{"XgoNative"}`, `Inputs: []string{"Node"}, Names: []string{"Join"}`, `Inputs: []string{"Node"}, Names: []string{"Look"}`, "func (p *Vertex) Link(a0 Leaf)")
	rejectSource(t, s, "type Node interface", "func (p *Vertex) Join", "func (p *Watcher) Look")
	// The variadic Leaf declaration needs source. This also affects Node,
	// its self-reference and callers on unrelated receivers.
	s = render("Join", "Link")
	wantSource(t, s, "type Leaf interface", "type Node interface", "func (p *Vertex) Join(a0 Node)", "func (p *Vertex) Link(a0 Leaf)", "func (p *Watcher) Look(a0 Node)")
	rejectSource(t, s, `Inputs: []string{"Node"}`, `Interface: "Node"`)
}

func TestCallbackProjectionFallback(t *testing.T) {
	const path = "example.org/events"
	pkg := checkPackage(t, path, `package events
type Node interface { Read() int; Update(...int) }
type Item struct{}
func (*Item) Read() int
func (*Item) Update(...int)
type Hub struct{}
func (*Hub) First(func(Node))
func (*Hub) Second(func(Node))
func (*Hub) Mixed(func(Node, any))
`, nil)
	render := func(methods ...string) string {
		t.Helper()
		group := packageBindings{Path: path, CallbackInputs: map[string]string{"Node": "lookup"},
			Objects: map[string]objectBinding{
				"Item": {Interface: "Node", HandleMethods: methods},
				"Hub":  {Methods: []string{"First", "Second", "Mixed"}},
			}}
		src, err := newManifest("host", group).generateBindings(xgofront.Packages{path: pkg}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	// A raw any in a different position must never acquire Node's methods.
	s := render("Read")
	wantSource(t, s, `Inputs: []string{"Node"}, Names: []string{"First", "Second"}`, "func (p *Hub) Mixed(a0 func(Node, any))", "fn(v0, a1)")
	rejectSource(t, s, "a1.(Node)", "func (p *Hub) First", "func (p *Hub) Second")
	// Source-only members force every consumer of Node back to source.
	s = render("Read", "Update")
	wantSource(t, s, "type Node interface", "func (p *Hub) First", "func (p *Hub) Second", "func (p *Hub) Mixed", "v0 = a0.(Node)")
	rejectSource(t, s, `Inputs: []string{"Node"}`, "return fn(v0")
	if n := strings.Count(s, "func ixgenCallback"); n != 2 {
		t.Fatalf("got %d callback helpers, want one per signature", n)
	}
}
