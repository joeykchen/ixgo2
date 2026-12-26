package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

var testSources = fstest.MapFS{
	"_script/types.go":           {Data: []byte("package api")},
	"_other/types.go":            {Data: []byte("package other")},
	"_script/sub/entry point.go": {Data: []byte("package api")},
	"_script/a.go":               {Data: []byte("package api")},
}

func TestBindingSources(t *testing.T) {
	const api = "example/api"
	imports := xgofront.Packages{
		api:             checkPackage(t, api, "package api; const Rate = 7", nil),
		"example/other": checkPackage(t, "example/other", "package other", nil),
	}
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: api, Names: []string{"Rate"}, Sources: []string{"_script/types.go"}},
		{Path: "example/other", Sources: []string{"_other/types.go"}},
		{Path: api, Sources: []string{"_script/sub/entry point.go"}},
	}}
	src, err := m.generateBindings(imports, testSources)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(src, []byte(`_ "embed"`)) != 1 || bytes.Count(src, []byte("ixgo2.SourcePackage{")) != 2 {
		t.Fatalf("expected one embed import and two source packages:\n%s", src)
	}
	wantSource(t, string(src),
		"const Rate = 7", `"entry point.go": ixgenSource0`, `"types.go": ixgenSource1`, `"types.go": ixgenSource2`,
		"//go:embed \"_script/sub/entry point.go\"\nvar ixgenSource0 string",
		"//go:embed \"_script/types.go\"\nvar ixgenSource1 string",
		"//go:embed \"_other/types.go\"\nvar ixgenSource2 string",
	)
	m.Bindings[0], m.Bindings[2] = m.Bindings[2], m.Bindings[0]
	if other, err := m.generateBindings(imports, testSources); err != nil || !bytes.Equal(src, other) {
		t.Fatalf("source generation depends on group order: %v\n%s", err, other)
	}
}

func TestMixedBindingSources(t *testing.T) {
	const path = "example/api"
	const embedded = "package api\r\nconst Host=1\r\n"
	const quoted = "package api; const Raw = `value`"
	const formatted = "package api\n\nconst Native = 2\n"
	host := fstest.MapFS{"_script/host.go": {Data: []byte(embedded)}}
	index := testIndex(xgofront.Packages{path: checkPackage(t, path, "package api", nil)})
	index.Dirs[path] = fstest.MapFS{
		"a.go": {Data: []byte("package api; const Native=2")},
		"z.go": {Data: []byte(quoted)},
	}
	groups := []packageBindings{
		{Path: path, Sources: []string{"_script/host.go"}, SourceFiles: []string{"z.go"}},
		{Path: path, SourceFiles: []string{"a.go"}},
	}
	m := manifest{Package: "host", Bindings: groups}
	want := ixgo2.SourcePackage{"package.go": "package api", "host.go": embedded, "a.go": formatted, "z.go": quoted}
	var first string
	for range 2 {
		g := newGenerator()
		g.splitRuntime("example/host/runtime")
		run, err := g.generateBindings(m, index, host)
		if err != nil {
			t.Fatal(err)
		}
		front, err := g.frontendSource(m)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, string(front), "//go:embed \"_script/host.go\"", `"host.go": ixgenSource0`, formatted, strconv.Quote(quoted))
		wantSource(t, string(run), string(want.Fingerprint()))
		rejectSource(t, string(run), "ixgenSource", "const Native")
		if first != "" && first != string(front) {
			t.Fatal("source order depends on binding group order")
		}
		first = string(front)
		groups[0], groups[1] = groups[1], groups[0]
	}
	groups[1].SourceFiles = []string{"host.go"}
	if _, err := newGenerator().generateBindings(m, index, host); err == nil || !strings.Contains(err.Error(), "duplicate source filename") {
		t.Fatalf("overlapping host and native filenames: %v", err)
	}
}

func TestRejectBindingSources(t *testing.T) {
	const api = "example/api"
	imports := xgofront.Packages{api: checkPackage(t, api, "package api", nil)}
	for _, file := range []string{"", ".", "../out.go", "/absolute.go", "a/../b.go", "dir//b.go", "C:/a.go",
		`dir\a.go`, "a.txt", "a*.go", "a?.go", "[ab].go", "all:a.go", "a\nvar b.go", "package.go",
		"_script/a.go", "other/a.go"} {
		m := manifest{Package: "host", Bindings: []packageBindings{
			{Path: api, Sources: []string{"_script/a.go"}},
			{Path: api, Sources: []string{file}},
		}}
		if _, err := m.generateBindings(imports, testSources); err == nil || !strings.Contains(err.Error(), api) {
			t.Errorf("invalid source %q: %v", file, err)
		}
	}
	imports["example/other"] = checkPackage(t, "example/other", "package other", nil)
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: api, Sources: []string{"_script/a.go"}},
		{Path: "example/other", Sources: []string{"_script/a.go"}},
	}}
	if _, err := m.generateBindings(imports, testSources); err == nil || !strings.Contains(err.Error(), "_script/a.go") {
		t.Errorf("duplicate source across packages: %v", err)
	}
}

func TestObjectSourceLiteral(t *testing.T) {
	const path = "example/meter"
	pkg := checkPackage(t, path, `package meter; type Meter struct{}; func (*Meter) Count() int`, nil)
	m := manifest{Package: "host", Bindings: []packageBindings{{
		Path: path, Objects: map[string]objectBinding{"Meter": {Methods: []string{"Count"}}},
	}}}
	src, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(src, []byte("`package meter\n")) || !bytes.Contains(src, []byte("\nfunc (p *Meter) Count() int")) {
		t.Fatalf("missing formatted object methods:\n%s", src)
	}
	for _, code := range []string{"package p\r\n", "package p\nconst s = `a`"} {
		if text, got, err := sourceLiteral([]byte(code), true); err != nil || got != strconv.Quote(code) || string(text) != code {
			t.Errorf("quoted source %q: %q, %v", code, got, err)
		}
	}
	if _, _, err := sourceLiteral([]byte("package p\nfunc ("), true); err == nil {
		t.Fatal("malformed declaration accepted")
	}
}

func TestSourceWrapperKeepsPublicName(t *testing.T) {
	const path = "example.org/wrap"
	imports := xgofront.Packages{path: checkPackage(t, path, "package wrap;func Compare(x,y any) int", nil)}
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: path, Names: []string{"Compare"}},
		{Path: path, Sources: []string{"wrapper.go"}},
	}}
	source := func(extra string) ([]byte, error) {
		src := `package wrap
func Compare(x,y any) int {return XgoCompare(x,y)}
`
		return m.generateBindings(imports, fstest.MapFS{"wrapper.go": {Data: []byte(src + extra)}})
	}
	got, err := source("")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"example.org/wrap.XgoCompare":`)) || bytes.Contains(got, []byte(`"example.org/wrap.Compare":`)) {
		t.Fatalf("incorrect binding: %s", got)
	}
	if _, err := source("func XgoCompare(any,any) int {return 0}"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("wrapper collision: %v", err)
	}
}

func TestGeneratedMethodSymbolConflict(t *testing.T) {
	const path = "example/meter"
	pkg := checkPackage(t, path, "package meter; type Meter struct{}; func (*Meter) Count() int", nil)
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: path, Objects: map[string]objectBinding{"Meter": {Methods: []string{"Count"}}}},
		{Path: path, Sources: []string{"api.go"}},
	}}
	for _, decl := range []string{"func XgoMeterCount() {}", "type XgoMeterCount int", "var XgoMeterCount int", "const XgoMeterCount = 1"} {
		files := fstest.MapFS{"api.go": {Data: []byte("package meter; " + decl)}}
		_, err := m.generateBindings(xgofront.Packages{path: pkg}, files)
		if err == nil || !strings.Contains(err.Error(), "generated symbol XgoMeterCount already exists") {
			t.Errorf("%s: got %v", decl, err)
		}
	}
}

func TestSourceNamespace(t *testing.T) {
	const path = "example.org/hub"
	pkg := checkPackage(t, path, `package hub; type Node struct{}; func (*Node) Read() int`, nil)
	m := manifest{Package: "host", Bindings: []packageBindings{
		{Path: path, Objects: map[string]objectBinding{"Node": {Methods: []string{"Read"}}}},
		{Path: path, Sources: []string{"types.go", "extra.go"}},
	}}
	const base = `package hub
	type Node struct{}
	type Other struct{}
	func (*Node) XgoNative() any{return nil}
	func (Other) Read() int{return 0}
	const Code=1
	var _=Code
	func init(){}
	`
	for _, decl := range []string{
		"func (Node) Read() int{return 0}",
		"func (*(Node)) Read() int{return 0}",
		"func (*Other) Read() int{return 0}",
		"var Code=2", "func Code(){}", "var Node int",
		"func init(){};var _=Code",
	} {
		files := fstest.MapFS{"types.go": {Data: []byte(base)}, "extra.go": {Data: []byte("package hub; " + decl)}}
		_, err := m.generateBindings(xgofront.Packages{path: pkg}, files)
		if strings.HasPrefix(decl, "func init") {
			if err != nil {
				t.Errorf("valid declarations rejected: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("%s: %v", decl, err)
		}
	}
}
