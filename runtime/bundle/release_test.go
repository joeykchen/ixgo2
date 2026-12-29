package bundle_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
)

// A plain Go host chooses its own tool and resource policy.
func TestRelease(t *testing.T) {
	code, err := compiler.Compile("main.go", "package main; func main() {}", nil)
	if err != nil {
		t.Fatal(err)
	}
	var wraps int
	l := bundle.Loader[*ixgo2.Program]{
		Host: ixgo2.Host{Entries: []string{"main"}},
		Spec: bundle.Spec{Name: "invoice", RequiredTools: []string{"renderer"}, Resources: &bundle.Resources{Root: "forms"}},
		Wrap: func(p *ixgo2.Program) *ixgo2.Program { wraps++; return p },
	}
	l.ExtraPaths = []string{"example.org/pdf", "example.org/pdf"}
	image, err := ixgo2.Publish(code, l.Host)
	if err != nil {
		t.Fatal(err)
	}
	hash := func(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
	form := []byte("total")
	m := bundle.Release{
		Host: "invoice", Image: image.Manifest, Extensions: map[string]string{"example.org/pdf": "v2"},
		Tags: []string{}, Tools: map[string]string{"renderer": "v1"},
		APISHA256: hash(nil), SourceSHA256: hash(nil),
		Assets: map[string]string{"forms/a": hash(form)},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		bundle.BytecodeFile: {Data: image.Data},
		bundle.ManifestFile: {Data: raw},
		"forms/a":           {Data: form},
	}
	unwrapped := l.Clone()
	unwrapped.Wrap = nil
	calls := 0
	unwrapped.Registrations = []func(ixgo2.Bindings){func(ixgo2.Bindings) { calls++ }}
	checkInvalid := func(p *ixgo2.Program, err error) {
		t.Helper()
		if p != nil || err != fs.ErrInvalid || calls != 0 {
			t.Errorf("invalid player ran %d registrations, result %v, error %v", calls, p, err)
		}
	}
	checkInvalid(unwrapped.LoadBytecode(image.Data))
	checkInvalid(unwrapped.Load(image.Data, raw))
	checkInvalid(unwrapped.Open(files))
	checkInvalid(unwrapped.OpenProject(fstest.MapFS{}, func(fs.FS) (*ixgo2.Program, error) { t.Error("opened sources"); return code, nil }))
	input := map[string][]byte{bundle.BytecodeFile: image.Data, bundle.ManifestFile: raw}
	checkInvalid(unwrapped.LoadFiles(input, ""))
	if len(input) != 2 {
		t.Fatal("consumed files")
	}

	player := l.Clone()
	l.Entries[0], l.ExtraPaths[0] = "other", "other"
	l.Spec.RequiredTools[0], l.Spec.Resources.Root = "other", "other"
	if p, err := player.Open(files); err != nil || p == nil {
		t.Fatal(p, err)
	}
	files["forms/a"].Data = []byte("changed")
	if _, err := player.OpenProject(files, func(fs.FS) (*ixgo2.Program, error) { t.Fatal("fell back on corrupt release"); return nil, nil }); err == nil || !strings.Contains(err.Error(), "forms/a") {
		t.Fatal(err)
	}
	pin := hash(raw)
	for _, bad := range []map[string][]byte{
		{bundle.BytecodeFile: image.Data},
		{bundle.BytecodeFile: image.Data, bundle.ManifestFile: append(raw, ' ')},
		{bundle.ManifestFile: raw},
		{bundle.BytecodeFile: nil, bundle.ManifestFile: raw},
	} {
		n := len(bad)
		if p, err := player.LoadFiles(bad, pin); p != nil || err == nil || len(bad) != n {
			t.Fatal("accepted or consumed invalid input", err)
		}
	}
	for name, corrupt := range map[string]func(*bundle.Release){
		"host":   func(m *bundle.Release) { m.Host = "other" },
		"extra":  func(m *bundle.Release) { m.Extensions["new"] = "1" },
		"path":   func(m *bundle.Release) { m.Extensions = map[string]string{"other": "1"} },
		"tools":  func(m *bundle.Release) { delete(m.Tools, "renderer") },
		"tags":   func(m *bundle.Release) { m.Tags = nil },
		"source": func(m *bundle.Release) { m.SourceSHA256 = "" },
		"api":    func(m *bundle.Release) { m.APISHA256 = "" },
		"asset":  func(m *bundle.Release) { m.Assets["../a"] = hash(form) },
		"image":  func(m *bundle.Release) { m.Image.Schema++ },
	} {
		var bad bundle.Release
		if err := json.Unmarshal(raw, &bad); err != nil {
			t.Fatal(err)
		}
		corrupt(&bad)
		sidecar, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := player.Load(image.Data, sidecar); p != nil || err == nil {
			t.Error("accepted", name)
		}
	}
	if wraps != 1 {
		t.Fatal("wrapped failed links", wraps)
	}
	in := map[string][]byte{bundle.BytecodeFile: image.Data, bundle.ManifestFile: raw, "forms/a": form}
	if p, err := player.LoadFiles(in, pin); err != nil || p == nil || len(in) != 1 || in["forms/a"] == nil {
		t.Fatal(err)
	}
	delete(files, bundle.ManifestFile)
	if _, err := player.Open(files); err == nil {
		t.Fatal("strict open accepted a bare image")
	}
	if _, err := player.OpenProject(files, nil); err != nil {
		t.Fatal(err)
	}
	delete(files, bundle.BytecodeFile)
	if p, err := player.OpenProject(files, func(fs.FS) (*ixgo2.Program, error) { return code, nil }); err != nil || p != code || wraps != 3 {
		t.Fatal(p, err, wraps)
	}
}
