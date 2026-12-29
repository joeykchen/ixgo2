package bundle_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/runtime/bundle"
)

func TestResourceInventory(t *testing.T) {
	r := bundle.Resources{Root: "reports/templates", SkipHidden: true}
	dir := fstest.MapFS{
		"reports/templates/empty":          {},
		"reports/templates/monthly/grid":   {Data: bytes.Repeat([]byte("table"), 21001)},
		"reports/templates/.old/grid":      {},
		"reports/templates/monthly/.cache": {},
		"reports/templates/link":           {Mode: fs.ModeSymlink, Data: []byte("empty")},
		"reports/other":                    {},
	}
	want := map[string]string{}
	for _, name := range []string{"reports/templates/empty", "reports/templates/monthly/grid"} {
		want[name] = fmt.Sprintf("%x", sha256.Sum256(dir[name].Data))
	}
	got, err := r.Digests(dir)
	if err != nil || !maps.Equal(got, want) {
		t.Fatal(got, err)
	}
	for range 2 {
		if err := r.Verify(dir, got); err != nil || !maps.Equal(got, want) {
			t.Fatal("changed inventory", got, err)
		}
	}
	all, err := (bundle.Resources{}).Digests(dir)
	if err != nil || len(all) != len(dir)-1 {
		t.Fatal(all, err)
	}
	for _, name := range []string{"reports/other", "reports/templates", "reports/templates/../other", "reports/templates/a/.b", "reports/templates/.old/grid"} {
		if err := r.Validate(map[string]string{name: want["reports/templates/empty"]}); err == nil {
			t.Fatal("accepted", name)
		}
	}
	for _, bad := range []string{"", strings.Repeat("0", 62), strings.Repeat("g", 64)} {
		if err := r.Validate(map[string]string{"reports/templates/empty": bad}); err == nil {
			t.Fatal("accepted malformed digest")
		}
	}
	const file = "reports/templates/empty"
	reject := func() {
		t.Helper()
		if err := r.Verify(dir, want); err == nil || !strings.Contains(err.Error(), file) {
			t.Fatal("missed change", err)
		}
	}
	dir[file].Data = []byte("edit")
	reject()
	delete(dir, file)
	reject()
	dir[file] = &fstest.MapFile{}
	delete(want, file)
	reject()
}

func TestResourceRoot(t *testing.T) {
	dir := fstest.MapFS{"a": {}}
	r := bundle.Resources{Root: "optional"}
	if got, err := r.Digests(dir); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if err := r.Verify(dir, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if r.Verify(dir, nil) == nil || r.Verify(nil, map[string]string{}) == nil {
		t.Fatal("accepted absent inventory or filesystem")
	}
	for _, root := range []string{"a", ".."} {
		r.Root = root
		if got, err := r.Digests(dir); err == nil || got != nil {
			t.Fatal(root, got, err)
		}
	}
}

func TestRootInventoryReservesOnlyReleaseFiles(t *testing.T) {
	dir := fstest.MapFS{
		bundle.BytecodeFile: {}, bundle.ManifestFile: {},
		"nested/" + bundle.BytecodeFile: {}, "nested/" + bundle.ManifestFile: {},
	}
	var r bundle.Resources
	got, err := r.Digests(dir)
	if err != nil || len(got) != 2 || got["nested/"+bundle.BytecodeFile] == "" || got["nested/"+bundle.ManifestFile] == "" {
		t.Fatal(got, err)
	}
	if err := r.Verify(dir, got); err != nil {
		t.Fatal(err)
	}
	for _, reserved := range []string{bundle.BytecodeFile, bundle.ManifestFile} {
		if r.Validate(map[string]string{reserved: got["nested/"+reserved]}) == nil {
			t.Fatal("reserved output listed as resource", reserved)
		}
	}
}
