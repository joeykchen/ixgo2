package main

import (
	"bytes"
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/gen"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestHostSpec(t *testing.T) {
	var group gen.Package
	if err := gen.Handle[*image.RGBA](&group, gen.Object{Methods: []string{"Opaque"}}); err != nil {
		t.Fatal(err)
	}
	if err := gen.Value[image.Rectangle](&group, gen.Object{Methods: []string{"Dx"}}); err != nil {
		t.Fatal(err)
	}
	spec := gen.HostSpec{Package: "geometry", Bindings: []gen.Package{group}}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	imports := xgofront.Packages{"image": checkPackage(t, "image", `package image
		type Rectangle struct{}
		func (Rectangle) Dx() int
		type RGBA struct{}
		func (*RGBA) Opaque() bool
	`, nil)}
	file := filepath.Join(t.TempDir(), "bindings.json")
	generate := func(data []byte) []byte {
		t.Helper()
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		m, err := readManifest(file)
		if err != nil {
			t.Fatal(err)
		}
		src, err := m.generateBindings(imports, nil)
		if err != nil {
			t.Fatal(err)
		}
		return src
	}
	const legacy = `{"package":"geometry","bindings":[{"path":"image","objects":{
		"RGBA":{"methods":["Opaque"]},"Rectangle":{"value":true,"methods":["Dx"]}
	}}]}`
	got := generate(data)
	if !bytes.Equal(got, generate([]byte(legacy))) {
		t.Fatal("typed and JSON manifests produced different bindings")
	}
	wantSource(t, string(got), "XgoRGBAOpaque", "XgoRectangleDx")
}

func TestStrictManifest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "api.json")
	const valid = `{"package":"host","bindings":[{"path":"example/api","names":["Read"]}]}`
	for _, tc := range []struct{ src, want string }{
		{valid, ""},
		{`{"package":"host","bindings":[{"path":"example/api","auto":true}],"lifecycle":{"factory":"Start"}}`, `unknown field "lifecycle"`},
		{valid + "{}", "unexpected data"},
		{valid + "]", "unexpected data"},
		{strings.Replace(valid, "host", "func", 1), "expected a target package"},
		{strings.Replace(valid, "example/api", "", 1), "bindings[0] is missing path"},
		{strings.Replace(valid, "bindings", "binding", 1), `unknown field "binding"`},
		{strings.Replace(valid, "names", "name", 1), `unknown field "name"`},
		{`{"package":"host","bindings":[{"path":"example/api","objects":{"File":{"method":["Read"]}}}]}`, `unknown field "method"`},
	} {
		if err := os.WriteFile(file, []byte(tc.src), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := readManifest(file)
		if tc.want == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("read %s: got %v, want %q", tc.src, err, tc.want)
		}
	}
}

func TestReadHints(t *testing.T) {
	files := fstest.MapFS{
		"shared.go": {Data: []byte("//ixgo:source\n\npackage records")},
		"api.go": {Data: []byte(`// Package records provides editable entries.
package records

//ixgo:exclude
func Debug() {}

type Entries struct{}
//ixgo:forward key
//ixgo:forward data
func (*Entries) Send(key, data any) {}
const ignored = "//ixgo:unknown"
`)},
		"plain.go":      {Data: []byte("not parsed")},
		"other_test.go": {Data: []byte("//ixgo:unknown")},
	}
	g := packageBindings{Objects: map[string]objectBinding{"Entries": {Methods: []string{"Read"}}}}
	var m manifest
	exports := packageExports("", files, "plain.go", "api.go", "shared.go")
	if err := readHints(&g, exports, exports.GoFiles[""]); err != nil {
		t.Fatal(err)
	}
	files["shared.go"].Data = []byte("invalid edit")
	m.Bindings = []packageBindings{g}
	if err := m.bindSourceImports(".", exports); err != nil {
		t.Fatal(err)
	}
	want := packageBindings{
		SourceFiles: []string{"shared.go"},
		Exclude:     []string{"Debug"},
		Objects: map[string]objectBinding{
			"Entries": {Methods: []string{"Read"}, Forward: []string{"Send.key", "Send.data"}},
		},
	}
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("got %+v, want %+v", g, want)
	}
}

func TestHostHintFile(t *testing.T) {
	const path = "example.org/records"
	mod, err := modfile.Parse("gox.mod", []byte("xgo 1.8.0\nproject main.doc Entries "+path+"\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{
		"shared.go": {Data: []byte("package records; func Run() {}")},
		"api.go": {Data: []byte(`package records
type Entries struct{}
func (*Entries) Send(key, data any) {}
func Debug() {}
func Setup() {}
`)},
		"native.go": {Data: []byte("package records; func Other() {}")},
	}
	exports := packageExports(path, files, "shared.go", "api.go")
	file := filepath.Join(t.TempDir(), "generate.go")
	read := func(hints string) (packageBindings, error) {
		t.Helper()
		if err := os.WriteFile(file, []byte("package host\n"+hints), 0600); err != nil {
			t.Fatal(err)
		}
		rules, err := readHostHints(file)
		if err != nil {
			return packageBindings{}, err
		}
		selection, err := rules.resolve(mod, exports)
		return selection.packageBindings, err
	}
	g, err := read(`//ixgo:source shared.go
//ixgo:exclude Debug Setup
//ixgo:forward Entries.Send.data
const ignored = "//ixgo:unknown"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := packageBindings{
		Path: path, SourceFiles: []string{"shared.go"}, Exclude: []string{"Debug", "Setup"},
		Objects: map[string]objectBinding{"Entries": {Forward: []string{"Send.data"}}},
	}
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("got %+v, want %+v", g, want)
	}
	for _, hint := range []string{
		"package", "package ./extra", "package example.org/...", "package extra.go",
		"unknown Debug", "exclude", "exclude Other", "exclude Entries", "exclude Debug Debug",
		"source native.go", "source shared.go shared.go", "forward Entries.Send.typo",
		"source Other", "source Entries.Send", "source Run Run",
		"forward Entries", "forward Entries.Send.data Entries.Send.data",
	} {
		if _, err := read("//ixgo:" + hint); err == nil || !strings.Contains(err.Error(), "generate.go:2:1:") {
			t.Errorf("%q: %v", hint, err)
		}
	}
	g, err = read("//ixgo:source shared.go\n//ixgo:exclude Run")
	if err != nil {
		t.Fatal(err)
	}
	if err := readHints(&g, exports, exports.GoFiles[path]); err == nil || !strings.Contains(err.Error(), "shared source") {
		t.Fatalf("excluded function in shared source: %v", err)
	}
	mod.Projects = append(mod.Projects, &modfile.Project{PkgPaths: []string{"example.org/other"}})
	if _, err := read("//ixgo:exclude Debug"); err == nil || !strings.Contains(err.Error(), "single framework package") {
		t.Fatalf("ambiguous framework: %v", err)
	}
	t.Setenv("GOFILE", file)
	if g, err := read("//ixgo:package example.org/extra strings"); err != nil || g.Path != "" {
		t.Fatalf("package selection should work across frameworks: %+v, %v", g, err)
	}
	if _, err := read(`const example = "//ixgo:package example.org/extra"`); err == nil || !strings.Contains(err.Error(), "no //ixgo: directives") {
		t.Fatalf("explicit hints file without directives: %v", err)
	}
	if h, err := readHostHints(""); err != nil || len(h.packages)+len(h.directives) != 0 {
		t.Fatalf("GOFILE without directives should leave multiple frameworks alone: %+v, %v", h, err)
	}
}

func TestInvalidHints(t *testing.T) {
	file := fstest.MapFS{"shared.go": {Data: []byte("//ixgo:source\n\npackage test\n//ixgo:exclude\nfunc Debug() {}")}}
	if err := readHints(new(packageBindings), packageExports("", file), []string{"shared.go"}); err == nil || !strings.Contains(err.Error(), "shared source") {
		t.Fatalf("excluded function would still be included in shared source: %v", err)
	}
	for _, tc := range []struct{ hint, decl string }{
		{"unknown", "type Entry struct{}"},
		{"source", "func Start()"},
		{"exclude", "func (*Entry) Show()"},
		{"exclude", "func private()"},
		{"exclude", "\nfunc Detached()"},
		{"exclude", "var Unrelated int\nfunc Next() {}"},
		{"exclude", ""},
		{"forward data", "func Start(data any)"},
		{"forward data", "func (*Entry) Show(other any)"},
		{"forward _", "func (*Entry) Show(_ any)"},
	} {
		file := fstest.MapFS{"bad.go": {Data: []byte("package test\n//ixgo:" + tc.hint + "\n" + tc.decl)}}
		err := readHints(new(packageBindings), packageExports("", file), []string{"bad.go"})
		if err == nil || !strings.Contains(err.Error(), "bad.go:2:1: //ixgo:"+tc.hint) {
			t.Errorf("%s on %s: %v", tc.hint, tc.decl, err)
		}
	}
}
