package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestProxySelection(t *testing.T) {
	const path = "example.com/fixture"
	const source = `package ixgenReceiver
 type Item struct{}
 type Alias = Item
 type Container struct{Item}
 type Box[T any] struct{}
 type private struct{}
 func (*Item) Update(string) int
 func (*Item) Hidden()
 func (Item) Value() int
 func (*Item) Unpack() (int,int)
 func (*Item) Many(...int)
 func (*Item) Read(any)
 func (*Item) Object() *Item
 func (*Item) hidden()
 func Score() int`
	imports := xgofront.Packages{path: checkPackage(t, path, source, nil)}
	g := packageBindings{Path: path, Names: []string{"Score"}, ProxyTypes: map[string][]string{"Item": {"Update"}}}
	m := manifest{Package: "host", Bindings: []packageBindings{g}}
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("ixgenReceiver[_ixgenReceiver.Item]")) || bytes.Contains(got, []byte("Hidden")) || !bytes.Contains(got, []byte(".Score")) {
		t.Fatalf("unexpected proxy output:\n%s", got)
	}
	for _, test := range []struct{ typ, method, part string }{
		{"Item", "Value", "pointer receiver"}, {"Container", "Update", "declared pointer"},
		{"private", "Update", "exported defined type"}, {"Alias", "Update", "defined type"},
		{"Box", "Update", "non-generic"}, {"Item", "hidden", "exported method"},
		{"Item", "Missing", "exported method"}, {"Item", "Many", "fixed arguments"},
		{"Item", "Unpack", "at most one"}, {"Item", "Read", "unsupported parameter"},
		{"Item", "Object", "unsupported result"},
	} {
		m.Bindings[0].ProxyTypes = map[string][]string{test.typ: {test.method}}
		_, err := m.generateBindings(imports, nil)
		if err == nil || !strings.Contains(err.Error(), test.part) || !strings.Contains(err.Error(), test.typ) {
			t.Errorf("%s.%s: %v", test.typ, test.method, err)
		}
	}
	for _, proxies := range []map[string][]string{{"Item": {}}, {"Item": {"Update", "Update"}}} {
		m.Bindings[0].ProxyTypes = proxies
		if _, err := m.generateBindings(imports, nil); err == nil {
			t.Errorf("accepted %+v", proxies)
		}
	}
	m.Bindings = []packageBindings{g, g}
	if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "duplicate binding") {
		t.Fatal(err)
	}

}

func TestProxyReserved(t *testing.T) {
	for _, path := range []string{"bytes", "os"} {
		imports := xgofront.Packages{path: checkPackage(t, path, "package "+path+"; type Exit struct{};func(*Exit)Run()", nil)}
		m := manifest{Package: "host", Bindings: []packageBindings{{Path: path, ProxyTypes: map[string][]string{"Exit": {"Run"}}}}}
		if _, err := m.generateBindings(imports, nil); err == nil {
			t.Errorf("accepted reserved symbol %s.Exit", path)
		}
	}
}

func TestClassDiscovery(t *testing.T) {
	const path = "fixture/tools"
	pkg := checkPackage(t, path, `package tools
 const XGoPackage = true
 const Rate = 7
 const Red = 0.25
 func XGot_Book_Main()
 func Scale(int, int) int
 type Book struct{ Other }
 func (*Book) Read() int
 func (*Book) Add__0(int)
 func (*Book) Add__1(string)
 func (*Book) bad()
 func (*Book) Bad(*int)
 func (Book) Value() int
 type Page struct{}
 func (*Page) Read() int
 type Other struct{}
 func (*Other) Promoted()
 `, nil)
	imports := xgofront.Packages{path: pkg}
	var diag strings.Builder
	m, err := discoverManifest("host", imports, []string{path}, map[string][]string{path: {"Book", "Page"}}, false, &diag)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Bindings) != 1 {
		t.Fatalf("unexpected bindings %+v", m)
	}
	g := &m.Bindings[0]
	if len(g.ProxyTypes) != 2 || strings.Join(g.ProxyTypes["Book"], ",") != "Add__0,Add__1,Read" ||
		strings.Join(g.ProxyTypes["Page"], ",") != "Read" || strings.Join(g.Names, ",") != "Rate,Scale" || len(g.Effects) != 0 {
		t.Fatalf("discovered %+v", g)
	}
	for _, rejected := range []string{"Bad:", "Value:", "Promoted:", "Red:"} {
		if !strings.Contains(diag.String(), rejected) {
			t.Errorf("missing %q in %s", rejected, diag.String())
		}
	}
	// Regeneration must not add removed capabilities, even on the same type.
	g.ProxyTypes["Book"] = []string{"Add__1"}
	delete(g.ProxyTypes, "Page")
	g.Names = []string{"Rate"}
	out, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte("Add__1")) || !bytes.Contains(out, []byte("const Rate = 7")) {
		t.Fatalf("missing bindings:\n%s", out)
	}
	for _, unlisted := range []string{"Read", "Add__0", "Page", "Scale"} {
		if bytes.Contains(out, []byte(unlisted)) {
			t.Errorf("bound unlisted %s", unlisted)
		}
	}
	// Plain Go import discovery still offers package functions only.
	plain, err := discoverManifest("host", imports, []string{path}, nil, false, &diag)
	if err != nil || len(plain.Bindings) != 1 || strings.Join(plain.Bindings[0].Names, ",") != "Scale,XGot_Book_Main" || len(plain.Bindings[0].ProxyTypes) != 0 {
		t.Fatalf("ordinary imports: %+v, %v", plain, err)
	}
}

func TestMethodDiscoveryMatchesExplicitGrant(t *testing.T) {
	const path = "example.org/host"
	pkg := checkPackage(t, path, `package host
type Node struct{ Base }
type Base struct{}
func (*Base) Promoted() int
func (*Node) Valid()
func (*Node) Many(...int)
func (*Node) Pair() (int,int)`, nil)
	imports := xgofront.Packages{path: pkg}
	for _, objects := range []bool{false, true} {
		var diag strings.Builder
		m, err := discoverManifest("adapter", imports, []string{path}, map[string][]string{path: {"Node"}}, objects, &diag)
		if err != nil {
			t.Fatal(err)
		}
		src, err := m.generateBindings(imports, nil)
		if err != nil || strings.Contains(string(src), "Promoted") != objects || objects && !strings.Contains(string(src), "ixgenHandle[*host.Node]") {
			t.Fatalf("objects=%v: %v\n%s", objects, err, src)
		}
		for _, method := range []string{"Many", "Pair"} {
			if objects {
				m.Bindings[0].Objects["Node"] = objectBinding{Methods: []string{method}}
			} else {
				m.Bindings[0].ProxyTypes["Node"] = []string{method}
			}
			_, err := m.generateBindings(imports, nil)
			if objects && (err != nil || !strings.Contains(string(src), method)) {
				t.Fatalf("missing generated object method %s: %v", method, err)
			}
			if !objects && (err == nil || !strings.Contains(diag.String(), "skip "+err.Error()+"\n")) {
				t.Fatalf("objects=%v: discovery %q, explicit %v", objects, diag.String(), err)
			}
		}
	}
}
