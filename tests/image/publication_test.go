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

func TestHostRawImage(t *testing.T) {
	calls := 0
	bindings := x.Bindings{"Start": func() { calls++ }}
	h := ixgotest.Player(t, bindings)
	h.DefaultContract = func(string) uint64 { t.Fatal("raw load consulted contracts"); return 0 }
	p := ixgotest.Compile(t, `import "os"
func init(){ Start(); os.Exit(19) }
func main(){ panic("after exit") }`, bindings)
	data := ixgotest.Marshal(t, p)
	badTarget := h
	badTarget.Target = "other"
	missing := h
	missing.Entries = []string{"main", "missing"}
	for _, bad := range []x.Host{badTarget, missing, {}} {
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
	bindings := x.Bindings{"Setup": func() { count++ }, "Next": func(i int) int { return i + 1 }}
	h := ixgotest.Player(t, bindings, "main", "Run", "Run")
	h.Contracts = map[string]uint64{"Next": 1}
	p, err := compiler.Compile("app.go", `package main
 func init(){Setup()}
 func main(){Run()}
 func Run()int{return Next(7)}`, bindings)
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
	bindings["Unused"] = func() {}

	bindings["Next"] = func(i int) int { return i + 2 }
	h = ixgotest.Player(t, bindings, "Run", "main")
	h.Contracts = map[string]uint64{"Next": 1, "Unused": 3}
	h.Entries = []string{"Run", "main"}
	for _, tc := range []struct {
		name   string
		change func(*x.Host, *x.Manifest)
		hint   string
	}{
		{"schema", func(_ *x.Host, m *x.Manifest) { m.Schema++ }, "schema"},
		{"format", func(_ *x.Host, m *x.Manifest) { m.Format++ }, "format"},
		{"image", func(_ *x.Host, m *x.Manifest) { m.ImageID = "" }, "image ID"},
		{"target", func(_ *x.Host, m *x.Manifest) { m.Target = "other" }, "target"},
		{"host target", func(h *x.Host, _ *x.Manifest) { h.Target = "other" }, "target"},
		{"entry", func(_ *x.Host, m *x.Manifest) { m.Entries = nil }, "entries"},
		{"missing", func(h *x.Host, _ *x.Manifest) { h.Entries = []string{"Absent"} }, "Absent"},
		{"no entries", func(h *x.Host, _ *x.Manifest) { h.Entries = nil }, "entry"},
		{"omitted", func(_ *x.Host, m *x.Manifest) { m.Imports = nil }, "Next"},
		{"extra", func(_ *x.Host, m *x.Manifest) { m.Imports = append(m.Imports, m.Imports[0]) }, "Next"},
		{"adapter", func(h *x.Host, _ *x.Manifest) { h.Contracts = map[string]uint64{"Next": 2} }, "Next"},
		{"absent policy", func(h *x.Host, _ *x.Manifest) { h.Contracts = nil }, "Next"},
		{"frame", func(h *x.Host, _ *x.Manifest) {
			h.Registrations = []func(x.Bindings){func(b x.Bindings) { b["Next"] = x.HostFunc[func(int) int](func(f x.CallFrame) { f.SetInt(0, 1) }) }}
		}, "manifest binding"},
		{"missing binding", func(h *x.Host, _ *x.Manifest) {
			h.Registrations = []func(x.Bindings){func(b x.Bindings) { delete(b, "Setup") }}
		}, "Setup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifest x.Manifest
			if err := json.Unmarshal(raw, &manifest); err != nil {
				t.Fatal(err)
			}
			host := h.Clone()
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
	bindings := x.Bindings{"p.T.M": method, "q.R.M": method}
	h := ixgotest.Player(t, bindings, "main")
	h.Contracts = map[string]uint64{"p.T.M": 1, "q.R.M": 2}
	check := func() {
		t.Helper()
		if _, _, err := h.Snapshot(); err == nil {
			t.Fatal("composed invalid host")
		}
		if _, _, err := h.Inspect(image); err == nil {
			t.Fatal("published invalid host")
		}
	}
	h.Registrations = []func(x.Bindings){func(b x.Bindings) { b["q.(R).M"] = method }}
	check()
	h.Registrations = nil
	h.Contracts["q.(R).M"] = 6
	check()
	delete(h.Contracts, "q.(R).M")
	if _, _, err := h.Inspect(image); err != nil {
		t.Fatalf("repaired host failed to publish: %v", err)
	}
}

func TestPublicationRejectsHeaderBeforeLinking(t *testing.T) {
	code := ixgotest.Compile(t, "func Run(){}", nil)
	h := x.Host{Entries: []string{"Run"}}
	data := ixgotest.Marshal(t, code)
	_, m, err := h.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	h.Target = m.Target
	if h.Target == "" {
		t.Fatal("expected a compiled target")
	}
	pub := h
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
	bindings := x.Bindings{"Next": func(i int) int { return i + 1 }}
	h := ixgotest.Player(t, bindings, "Run")
	h.DefaultContract = func(name string) uint64 {
		if name != "Next" {
			t.Fatalf("unexpected lookup %s", name)
		}
		lookups++
		return 1
	}
	p, err := compiler.Compile("run.go", `package main; func Run()int{return Next(Next(1))}`, bindings)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	if _, err := h.LoadBytecode(data); err != nil || lookups != 0 {
		t.Fatal(err, lookups)
	}
	empty := h
	empty.Entries = nil
	empty.Registrations = []func(x.Bindings){func(x.Bindings) { t.Error("missing entries triggered registration") }}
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
		if _, err := h.Load(data, manifest); err == nil || lookups != before {
			t.Fatal("override must invalidate the manifest without querying defaults", err, lookups)
		}
	}
}

func TestPublicationDefaults(t *testing.T) {
	p := ixgotest.Compile(t, "func main(){};func Open(){}", nil)
	data := ixgotest.Marshal(t, p)
	defaults := []string{"main", "Open", "main"}
	host := x.Host{DefaultEntries: func(linked *x.Program) []string {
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
	h, err := x.NewHost(x.LoadOptions{ScopedExits: rules})
	if err != nil {
		t.Fatal(err)
	}
	h.Entries = []string{"Run"}
	_, m, err := h.Inspect(data)
	if err != nil || len(m.Imports) != 1 || m.Imports[0].Mode != "frame" {
		t.Fatal(m.Imports, err)
	}
	h.Registrations = []func(x.Bindings){func(b x.Bindings) { b["Stop"] = stop }}
	if _, err := h.Load(data, m); err != nil {
		t.Fatal(err)
	}
	h.Registrations = []func(x.Bindings){func(b x.Bindings) { b["Stop"] = func(any, int) {} }}
	if _, err := h.Load(data, m); err == nil {
		t.Fatal("accepted native replacement for a frame adapter")
	}
}

func TestPublish(t *testing.T) {
	var links, calls int
	code := ixgotest.Compile(t, `func init(){Notify()}; func main(){}; func Create(){}; func Unused(){}`,
		x.Bindings{"Notify": func() { t.Fatal("called builder's binding") }})
	publisher := x.Host{
		DefaultEntries: func(*x.Program) []string { return []string{"main", "Create"} },
	}
	publisher.Registrations = []func(x.Bindings){func(b x.Bindings) {
		links++
		b["Notify"] = func() { calls++ }
	}}
	publisher.Contracts = map[string]uint64{"Notify": 1}
	for _, bad := range []x.Host{{Target: "other", Entries: []string{"main"}}, {Entries: []string{"missing"}}} {
		bad.Registrations = publisher.Registrations
		if _, err := x.Publish(code, bad); err == nil || links != 0 {
			t.Fatal("invalid target/entry reached registration", err, links)
		}
	}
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
	for _, target := range []x.Host{{}, publisher, {Entries: []string{"main"}}} {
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
