package image_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
)

func TestPublicationHostRawImage(t *testing.T) {
	calls := 0
	h := x.PublicationHost{
		Bindings:        x.Bindings{"Start": func() { calls++ }},
		DefaultContract: func(string) uint64 { t.Fatal("raw load consulted contracts"); return 0 },
	}
	p := ixgotest.Compile(t, `import "os"
func init(){ Start(); os.Exit(19) }
func main(){ panic("after exit") }`, h.Bindings)
	data := ixgotest.Marshal(t, p)
	for _, bad := range []x.PublicationHost{
		{Bindings: h.Bindings, Target: "other"},
		{Bindings: h.Bindings, Entries: []string{"main", "missing"}},
		{},
	} {
		if status, err := bad.RunBytecode(data); err == nil || status != 2 || calls != 0 {
			t.Fatalf("invalid host: %d, %v, ran %d times", status, err, calls)
		}
	}
	if _, err := h.LoadBytecode(data); err != nil || calls != 0 {
		t.Fatal(err, calls)
	}
	if status, err := h.RunBytecode(data); err != nil || status != 19 || calls != 1 {
		t.Fatal(status, err, calls)
	}
}

func TestPublication(t *testing.T) {
	count := 0
	h := x.PublicationHost{
		Bindings:  x.Bindings{"Setup": func() { count++ }, "Next": func(i int) int { return i + 1 }},
		Contracts: map[string]uint64{"Next": 1}, Entries: []string{"main", "Run", "Run"},
	}
	p, err := compiler.Compile("app.go", `package main
 func init(){Setup()}
 func main(){Run()}
 func Run()int{return Next(7)}`, h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	_, m, err := h.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Entries, []string{"Run", "main"}) || len(m.Imports) != 2 || m.Imports[0].Name != "Next" || m.Imports[0].Contract != 1 || m.Imports[0].Signature == "" || m.Imports[1].Name != "Setup" || m.ImageID == "" {
		t.Fatalf("%+v", m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	h.Bindings["Unused"] = func() {}
	h.Contracts["Unused"] = 3
	h.Bindings["Next"] = func(i int) int { return i + 2 }
	h.Entries = []string{"Run", "main"}
	for _, tc := range []struct {
		name   string
		change func(*x.PublicationHost, *x.Manifest)
		hint   string
	}{
		{"schema", func(_ *x.PublicationHost, m *x.Manifest) { m.Schema++ }, "schema"},
		{"format", func(_ *x.PublicationHost, m *x.Manifest) { m.Format++ }, "format"},
		{"image", func(_ *x.PublicationHost, m *x.Manifest) { m.ImageID = "" }, "image ID"},
		{"target", func(_ *x.PublicationHost, m *x.Manifest) { m.Target = "other" }, "target"},
		{"host target", func(h *x.PublicationHost, _ *x.Manifest) { h.Target = "other" }, "target"},
		{"entry", func(_ *x.PublicationHost, m *x.Manifest) { m.Entries = nil }, "entries"},
		{"missing", func(h *x.PublicationHost, _ *x.Manifest) { h.Entries = []string{"Absent"} }, "Absent"},
		{"no entries", func(h *x.PublicationHost, _ *x.Manifest) { h.Entries = nil }, "entry"},
		{"omitted", func(_ *x.PublicationHost, m *x.Manifest) { m.Imports = nil }, "Next"},
		{"extra", func(_ *x.PublicationHost, m *x.Manifest) { m.Imports = append(m.Imports, m.Imports[0]) }, "Next"},
		{"adapter", func(h *x.PublicationHost, _ *x.Manifest) { h.Contracts = map[string]uint64{"Next": 2} }, "Next"},
		{"absent policy", func(h *x.PublicationHost, _ *x.Manifest) { h.Contracts = nil }, "Next"},
		{"frame", func(h *x.PublicationHost, _ *x.Manifest) {
			h.Bindings["Next"] = x.HostFunc[func(int) int](func(f x.CallFrame) { f.SetInt(0, 1) })
		}, "manifest binding"},
		{"missing binding", func(h *x.PublicationHost, _ *x.Manifest) { delete(h.Bindings, "Setup") }, "Setup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifest x.Manifest
			if err := json.Unmarshal(raw, &manifest); err != nil {
				t.Fatal(err)
			}
			host := h
			host.Bindings = h.Bindings.Clone()
			tc.change(&host, &manifest)
			if p, err := host.Load(data, manifest); p != nil || err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("program %p, error %v, want %s", p, err, tc.hint)
			}
		})
	}
	linked, err := h.Load(data, m)
	if err != nil || count != 0 {
		t.Fatal(err, count)
	}
	if got := ixgotest.Run(t, linked, "Run").Int(); got != 9 || count != 1 {
		t.Fatal(got, count)
	}
}

func TestInvalidMethodContracts(t *testing.T) {
	image := ixgotest.Marshal(t, ixgotest.Compile(t, "func main() {}", nil))
	method := x.DirectMethod(func(x.MethodCall) x.Value { return x.Value{} })
	h := x.PublicationHost{
		Entries:   []string{"main"},
		Bindings:  x.Bindings{"p.T.M": method, "q.R.M": method},
		Contracts: map[string]uint64{"p.T.M": 1, "q.R.M": 2},
		DefaultContract: func(name string) uint64 {
			switch name {
			case "(p.T).M":
				return 3
			case "(q.R).M":
				return 4
			}
			return 5
		},
	}
	check := func() {
		t.Helper()
		// Exact overrides remain readable even on an invalid host.
		for _, name := range []string{"(p.T).M", "(q.R).M"} {
			if got := h.Contract(name); got != h.DefaultContract(name) {
				t.Fatalf("resolved %q on an invalid host to %d", name, got)
			}
		}
		if h.Contract("p.T.M") != 1 {
			t.Fatal("lost the exact override")
		}
		if _, err := h.WithExtensions(); err == nil {
			t.Fatal("composed an invalid host")
		}
		if _, _, err := h.Inspect(image); err == nil {
			t.Fatal("published an invalid host")
		}
	}
	h.Bindings["q.(R).M"] = method
	check()
	delete(h.Bindings, "q.(R).M")
	h.Contracts["q.(R).M"] = 6
	check()
	delete(h.Contracts, "q.(R).M")
	if h.Contract("(p.T).M") != 3 || h.Contract("p.T.M") != 1 {
		t.Fatal("editing the host changed literal contract lookups")
	}
	if _, _, err := h.Inspect(image); err != nil {
		t.Fatalf("repaired host failed to publish: %v", err)
	}
}

func TestPublicationRejectsHeaderBeforeLinking(t *testing.T) {
	code := ixgotest.Compile(t, "func Run(){}", nil)
	h := x.PublicationHost{Entries: []string{"Run"}}
	data := ixgotest.Marshal(t, code)
	_, m, err := h.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	h.Target = m.Target
	if h.Target == "" {
		t.Fatal("expected a compiled target")
	}
	pub := x.NewPublisher(h)
	pub.Registrations = []func(x.Bindings){func(x.Bindings) { t.Error("invalid manifest reached registration") }}
	for name, change := range map[string]func(*x.Manifest){
		"schema":   func(m *x.Manifest) { m.Schema++ },
		"format":   func(m *x.Manifest) { m.Format++ },
		"image ID": func(m *x.Manifest) { m.ImageID = "different" },
		"target":   func(m *x.Manifest) { m.Target = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := m
			change(&bad)
			if p, err := pub.Load(data, bad); p != nil || err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("got %p, %v, expected %s mismatch", p, err, name)
			}
		})
	}
	if _, err := pub.Load(data[:2], m); err == nil {
		t.Fatal("short image accepted")
	}
	data[len(data)-1] ^= 1
	if _, err := h.Load(data, m); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("accepted a corrupted body", err)
	}
}

func TestPublicationDefaultContract(t *testing.T) {
	lookups := 0
	h := x.PublicationHost{
		Bindings: x.Bindings{"Next": func(i int) int { return i + 1 }},
		DefaultContract: func(name string) uint64 {
			if name != "Next" {
				t.Fatalf("unexpected lookup %s", name)
			}
			lookups++
			return 1
		},
		Entries: []string{"Run"},
	}
	p, err := compiler.Compile("run.go", `package main; func Run()int{return Next(Next(1))}`, h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	if _, err := h.LoadBytecode(data); err != nil || lookups != 0 {
		t.Fatal(err, lookups)
	}
	empty := h
	empty.Entries = nil
	if _, _, err := empty.Inspect(data); err == nil || lookups != 0 {
		t.Fatal("inspection with no entries reached the linker", err, lookups)
	}
	_, manifest, err := h.Inspect(data)
	if err != nil || lookups != 1 || len(manifest.Imports) != 1 || manifest.Imports[0].Contract != 1 {
		t.Fatal(err, manifest)
	}
	if _, err := h.Load(data, manifest); err != nil || lookups != 2 {
		t.Fatal("expected a fresh lookup on reload", err, lookups)
	}
	before := lookups
	for _, id := range []uint64{2, 0} {
		h.Contracts = map[string]uint64{"Next": id}
		if h.Contract("Next") != id {
			t.Fatal("missing override")
		}
		if _, err := h.Load(data, manifest); err == nil || lookups != before {
			t.Fatal("override must invalidate the manifest without querying defaults", err, lookups)
		}
	}
}

func TestPublicationDefaults(t *testing.T) {
	p := ixgotest.Compile(t, "func main(){};func Open(){}", nil)
	data := ixgotest.Marshal(t, p)
	defaults := []string{"main", "Open", "main"}
	host := x.PublicationHost{DefaultEntries: func(linked *x.Program) []string {
		if !linked.HasFunction("Open") {
			t.Fatal("missing linked entry")
		}
		return defaults
	}}
	_, manifest, err := host.Inspect(data)
	if err != nil || manifest.Imports != nil || !slices.Equal(manifest.Entries, []string{"Open", "main"}) || defaults[0] != "main" {
		t.Fatal(err, manifest.Entries, defaults)
	}
	manifest.Entries = []string{"main"}
	if _, err := host.Load(data, manifest); err == nil {
		t.Fatal("manifest supplied its own launch set")
	}
	host.DefaultEntries = func(*x.Program) []string { return nil }
	if _, _, err := host.Inspect(data); err == nil {
		t.Fatal("empty defaults")
	}
	host.Entries = []string{"main"}
	host.DefaultEntries = func(*x.Program) []string { t.Fatal("explicit entries ignored"); return nil }
	if _, err := host.Load(data, manifest); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationScopedMode(t *testing.T) {
	stop := x.HostFunc[func(any, int)](func(x.CallFrame) {})
	rules := []x.ScopedExit{{Scope: "With", Exit: "Stop", Code: 17, Invoke: func(cb func()) { cb() }, Host: stop}}
	opt := compiler.Options{ScopedExits: rules}
	p, err := opt.CompileFiles(map[string]string{"main.go": "package main;func Run(){Stop(nil,7)}"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	h := x.PublicationHost{Entries: []string{"Run"}, Options: x.LoadOptions{ScopedExits: rules}}
	_, m, err := h.Inspect(data)
	if err != nil || len(m.Imports) != 1 || m.Imports[0].Mode != "frame" {
		t.Fatal(m.Imports, err)
	}
	h.Bindings = x.Bindings{"Stop": stop}
	if _, err := h.Load(data, m); err != nil {
		t.Fatal(err)
	}
	h.Bindings["Stop"] = func(any, int) {}
	if _, err := h.Load(data, m); err == nil {
		t.Fatal("accepted native replacement for a frame adapter")
	}
}

func TestPublish(t *testing.T) {
	var links, calls int
	code := ixgotest.Compile(t, `func init(){Notify()}; func main(){}; func Create(){}; func Unused(){}`,
		x.Bindings{"Notify": func() { t.Fatal("called builder's binding") }})
	publisher := x.NewPublisher(x.PublicationHost{
		DefaultEntries: func(*x.Program) []string { return []string{"main", "Create"} },
	})
	publisher.Registrations = []func(x.Bindings){func(b x.Bindings) {
		links++
		b["Notify"] = func() { calls++ }
	}}
	publisher.Contracts = map[string]uint64{"Notify": 1}
	pub, err := x.Publish(code, publisher)
	if err != nil {
		t.Fatal(err)
	}
	if links != 1 || calls != 0 || pub.Linked == code || !pub.Linked.HasFunction("Create") || pub.Linked.HasFunction("Unused") || !slices.Equal(pub.Manifest.Entries, []string{"Create", "main"}) {
		t.Fatal(links, calls, pub.Manifest)
	}
	plan, err := x.SnapshotPlan(pub.Linked, "reports")
	if err != nil || plan.ImageID != pub.Manifest.ImageID {
		t.Fatal(err, plan.ImageID, pub.Manifest.ImageID)
	}
	raw, err := json.Marshal(pub.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	reader := bundle.NewJSONReader(publisher.Load)
	player, err := reader.Open(fstest.MapFS{
		"report.ixb": {Data: pub.Data}, "manifest.json": {Data: raw},
	}, "report.ixb", "manifest.json")
	if err != nil || links != 2 || calls != 0 {
		t.Fatal(links, calls, err)
	}
	for _, p := range []*x.Program{pub.Linked, player} {
		if status, err := p.RunMain(); status != 0 || err != nil {
			t.Fatal(status, err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	publisher.Entries = []string{"main"}
	trimmed, err := x.Publish(code, publisher)
	if err != nil || trimmed.Linked.HasFunction("Create") {
		t.Fatal(err)
	}
	if _, err := publisher.Load(pub.Data, pub.Manifest); err == nil {
		t.Fatal("ignored entry override")
	}
	publisher.Entries = []string{"missing"}
	for _, target := range []x.Publisher{{}, publisher, x.NewPublisher(x.PublicationHost{}), x.NewPublisher(x.PublicationHost{Entries: []string{"main"}})} {
		if bad, err := x.Publish(code, target); err == nil || bad.Data != nil || bad.Linked != nil || bad.Manifest.ImageID != "" {
			t.Fatal("invalid publication produced output", err)
		}
	}
}

func TestManifestContractPrecision(t *testing.T) {
	const maxID = ^uint64(0)
	data, err := json.Marshal(x.BindingRequirement{Contract: maxID})
	if err != nil || !strings.Contains(string(data), `"contract":"18446744073709551615"`) {
		t.Fatalf("JSON loses precision: %s, %v", data, err)
	}
	var req x.BindingRequirement
	if err := json.Unmarshal(data, &req); err != nil || req.Contract != maxID {
		t.Fatal(req, err)
	}
}
