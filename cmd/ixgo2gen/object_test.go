package main

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestBindingScalarRequiresSameWidth(t *testing.T) {
	pkg := checkPackage(t, objectPath, objectAPI, nil)
	code := pkg.Scope().Lookup("Code").Type()
	if !bindingScalar(code, "int64") || bindingScalar(code, "int") || bindingScalar(pkg.Scope().Lookup("mode").Type(), "int") {
		t.Fatal("unexpected register selection for a named scalar or checked enum")
	}
}

const objectPath = "example.org/catalog"
const objectAPI = `package catalog
type Code int64
type mode int
const Read mode = 1
const Write mode = 2
const Ratio = 1.0/4
const Scale = 1.0
type Constraint interface{ ~int; Get() int }
type Entry struct{}
func (*Entry) Read() int
func (*Item) Save(*Entry)
type Item struct{Base}
type Base struct{}
func (*Base) Update__0(code Code) Code
func (*Item) Update__1(label string) int
func (*Item) Move(x, y float64)
func (*Item) Send(target, data any)
func (*Item) Store(other *Item)
func (*Item) Set(m mode)
func (*Item) Bad(...[]int)
func (*Item) XgoNative()
type Viewer interface{Open(string) bool}
`

func objectImports(t *testing.T) xgofront.Packages {
	return xgofront.Packages{objectPath: checkPackage(t, objectPath, objectAPI, nil)}
}

func TestHostObjects(t *testing.T) {
	imports := objectImports(t)
	m := newManifest("host",
		packageBindings{Path: objectPath, Literals: []string{"Read", "Ratio", "Scale"}, Scalars: map[string]string{"Code": "int"},
			Handles: []string{"*Item", "*Entry"}, UnwrapAny: true, Objects: map[string]objectBinding{
				"Item":   {Resolve: "catalog", Methods: []string{"Set", "Store", "Save", "Send", "Move", "Update__0", "Update__1"}, Forward: []string{"Send.data"}},
				"Viewer": {Methods: []string{"Open"}},
			}},
		// A declaration in a separate group suppresses just one generated object.
		packageBindings{Path: objectPath, Sources: []string{"_script/view.go"}},
	)
	m.BuildTag = "host_objects"
	root := fstest.MapFS{"_script/view.go": {Data: []byte("package catalog; type Viewer struct{owner any}; func(v *Viewer) XgoNative() any {return v.owner}")}}
	got, err := m.generateBindings(imports, root)
	if err != nil {
		t.Fatal(err)
	}
	if more, err := m.generateBindings(imports, root); err != nil || !bytes.Equal(got, more) {
		t.Fatalf("unstable output: %v", err)
	}
	wantSource(t, string(got),
		"//go:build host_objects",
		`"example.org/catalog.Item": ixgo2.NativeHandle`,
		"Access: ixgo2.OptionalHandle",
		"ixgo2.BindQuery(ixgenHandle[catalog1.Viewer], (catalog1.Viewer).Open)",
		"ixgo2.BindQuery(catalog, (*catalog1.Item).Update__1)",
		"ixgenHandle[*catalog1.Item](f.Any(1))",
		"catalog(f.Any(0)).Set(ixgenEnum(f.Int(1), catalog1.Read))",
		"catalog(f.Any(0)).Update__0(catalog1.Code(f.Int(1)))",
		"ixgo2.BindCommand2(catalog, (*catalog1.Item).Move)",
		"XgoItemSend(p.XgoNative(), ixgenArgument(a0), a1)",
		"func(any, int) int",
		"type Code = int",
		"const Ratio = 1.0 / 4.0",
		"const Scale = 1.0",
		`"example.org/catalog.Entry": ixgo2.NativeHandle`,
		"ixgenHandle[*catalog1.Entry]",
	)
	rejectSource(t, string(got), "type Viewer struct", "catalog1.Write", "XgoItemBad")
}

func TestResolvedObjectOpaqueAdapters(t *testing.T) {
	const path = "example.org/catalog"
	imports := xgofront.Packages{path: checkPackage(t, path, `package catalog
type Item struct{}
func (*Item) Ping(value any)
func (*Item) Mix(value any, amount float64)
func (*Item) Scale(x, y, z float64)
type Size int64
func (*Item) SetSize(Size)
func (*Item) Size() Size
func (*Item) Width(Size) int
func (*Item) Pages(string) int
`, nil)}
	m := newManifest("host", packageBindings{Path: path, Scalars: map[string]string{"Size": "int"}, Objects: map[string]objectBinding{
		"Item": {Resolve: "catalog", Methods: []string{"*"}},
	}})
	m.archive = "api.zip"
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src),
		"ixgo2.BindCommandAny(catalog, (*catalog1.Item).Ping)",
		"ixgo2.BindCommandAnyArg(catalog, (*catalog1.Item).Mix)",
		"ixgo2.BindCommand3(catalog, (*catalog1.Item).Scale)",
		"catalog(f.Any(0)).SetSize(catalog1.Size(f.Int(1)))",
		"catalog(f.Any(0)).Width(catalog1.Size(f.Int(1)))",
		"ixgo2.BindQuery(catalog, (*catalog1.Item).Pages)",
		"int(catalog(f.Any(0)).Size())")
	g := newGenerator()
	g.image.Hosts = map[string]bool{path + ".XgoItemMix": true, path + ".XgoItemScale": true, path + ".XgoItemPages": true}
	trimmed, err := g.generateBindings(m, testIndex(imports), nil)
	if err != nil {
		t.Fatal(err)
	}
	for key := range g.image.Hosts {
		if generatedContract(t, src, key) != generatedContract(t, trimmed, key) {
			t.Errorf("trimming changed %s contract", key)
		}
	}
	rejectSource(t, string(trimmed), "(*catalog1.Item).Ping")
}

func TestInvalidHostObjects(t *testing.T) {
	imports := objectImports(t)
	for _, tc := range []struct {
		want  string
		group packageBindings
	}{
		{"constraint interface", packageBindings{Objects: map[string]objectBinding{"Constraint": {Methods: []string{"Get"}}}}},
		{"exported method", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Missing"}}}}},
		{"duplicate binding", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Send", "Send"}}}}},
		{"duplicate binding", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Send"}}}, ProxyTypes: map[string][]string{"Item": {"Update__1"}}}},
		{"unsupported slice", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Bad"}}}}},
		{"reserved object", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"XgoNative"}}}}},
		{"resolve", packageBindings{Objects: map[string]objectBinding{"Item": {Resolve: "lookup(f.Any(0))", Methods: []string{"Send"}}}}},
		{"resolve", packageBindings{Objects: map[string]objectBinding{"Item": {Resolve: "ixgo2", Methods: []string{"Send"}}}}},
		{"selected constants", packageBindings{Literals: []string{"Ratio"}, Objects: map[string]objectBinding{"Item": {Methods: []string{"Set"}}}}},
		{"constant", packageBindings{Literals: []string{"Item"}}},
		{"scalar", packageBindings{Scalars: map[string]string{"Code": "string"}}},
		{"scalar", packageBindings{Scalars: map[string]string{"Code": "true"}}},
		{"type", packageBindings{Scalars: map[string]string{"Read": "int"}}},
		{"forward", packageBindings{UnwrapAny: true, Objects: map[string]objectBinding{"Item": {Methods: []string{"Send"}, Forward: []string{"Send.missing"}}}}},
		{"forward", packageBindings{UnwrapAny: true, Objects: map[string]objectBinding{"Item": {Methods: []string{"Update__0"}, Forward: []string{"Update__0.code"}}}}},
		{"forward", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Send"}, Forward: []string{"Send.data"}}}}},
		{"duplicate binding", packageBindings{Handles: []string{"*Entry"}, Objects: map[string]objectBinding{"Item": {Methods: []string{"Save"}}}, ProxyTypes: map[string][]string{"Entry": {"Read"}}}},
		{"unused handle", packageBindings{Handles: []string{"*Item"}, Objects: map[string]objectBinding{"Item": {Methods: []string{"Send"}}}}},
		{"unsupported type", packageBindings{Objects: map[string]objectBinding{"Item": {Methods: []string{"Store"}}}}},
	} {
		tc.group.Path = objectPath
		m := newManifest("host", tc.group)
		if _, err := m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want %q for %+v", err, tc.want, tc.group)
		}
	}
}

func TestObjectDiscovery(t *testing.T) {
	imports := objectImports(t)
	var diag strings.Builder
	m, err := discoverManifest("host", imports, []string{objectPath}, nil, true, &diag)
	if err != nil {
		t.Fatal(err)
	}
	group := m.Bindings[0]
	if got := strings.Join(group.Objects["Item"].Methods, ","); got != "Move,Send,Set,Update__0,Update__1" {
		t.Fatalf("selected %q, skipped %s", got, diag.String())
	}
	if len(group.Objects["Entry"].Methods) != 1 {
		t.Fatal(group)
	}
	if len(group.Objects["Constraint"].Methods) != 0 || len(group.ProxyTypes) != 0 || len(group.Objects["Viewer"].Methods) != 1 || !strings.Contains(diag.String(), "Bad:") {
		t.Fatal(group, diag.String())
	}
	if _, err := m.generateBindings(imports, nil); err != nil {
		t.Fatal(err)
	}
}
