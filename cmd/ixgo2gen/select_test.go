package main

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestExportPatterns(t *testing.T) {
	const path = "example.org/calendar"
	pkg := checkPackage(t, path, `package calendar
 type Calendar struct{}
 func (*Calendar) Date__0() int
 func (*Calendar) Date__1(int) int
 func (*Calendar) date__2() int
 func (*Calendar) Debug()
 type Slot struct{}
 func (*Slot) Name() string
 func Load__0() int
 func Load__1() int
 const Day1=1
 const Day2=2
 const Day3=3
 `, nil)
	render := func(methods, names, literals []string) ([]byte, error) {
		group := packageBindings{Path: path, Names: names, Literals: literals,
			Objects: map[string]objectBinding{
				"Calendar": {Methods: methods},
				"Slot":     {Symbols: map[string]string{"Name": "OriginalName"}},
			}}
		return (manifest{Package: "host", Bindings: []packageBindings{group}}).generateBindings(xgofront.Packages{path: pkg}, nil)
	}
	got, err := render([]string{"Date__*"}, []string{"Load__?"}, []string{"Day[12]"})
	if err != nil {
		t.Fatal(err)
	}
	want, err := render([]string{"Date__0", "Date__1"}, []string{"Load__0", "Load__1"}, []string{"Day1", "Day2"})
	if err != nil || !bytes.Equal(got, want) || !bytes.Contains(got, []byte("OriginalName")) {
		t.Fatalf("expanded grants differ: %v\n%s", err, got)
	}
	for _, test := range []struct {
		pattern []string
		msg     string
	}{
		{[]string{"Missing*"}, "matched no exported names"},
		{[]string{"Date["}, "invalid pattern"},
		{[]string{"Date__*", "Date__1"}, "duplicate binding"},
	} {
		if _, err := render(test.pattern, nil, nil); err == nil || !strings.Contains(err.Error(), test.msg) {
			t.Errorf("%v: %v", test.pattern, err)
		}
	}
}

func TestExportPatternsDoNotHideUnsupportedSignatures(t *testing.T) {
	m := manifest{Package: "host", Bindings: []packageBindings{{Path: objectPath, Objects: map[string]objectBinding{"Item": {Methods: []string{"Bad*"}}}}}}
	if _, err := m.generateBindings(objectImports(t), nil); err == nil || !strings.Contains(err.Error(), "unsupported slice") {
		t.Fatal(err)
	}
}

func TestObjectInterfaceSelection(t *testing.T) {
	const path = "example.org/editor"
	pkg := checkPackage(t, path, `package editor
type Readable interface{Read() string}
type Document interface{Readable; Save(int); OnLoad(); OnSave(); private()}
type Public = Document
type Wrong interface{Save(string)}
type Optional[T any] interface{Save(T)}
type Constraint interface{~int}
type File struct{Base}
type Base struct{}
func (*Base) Read() string
func (*File) Save(int)
func (*File) Extra__0()
func (*File) Internal()
`, nil)
	render := func(obj objectBinding) ([]byte, error) {
		m := manifest{Package: "host", Bindings: []packageBindings{{Path: path, Objects: map[string]objectBinding{"File": obj}}}}
		return m.generateBindings(xgofront.Packages{path: pkg}, nil)
	}
	got, err := render(objectBinding{Interface: "Public", Exclude: []string{"On*"}, Methods: []string{"Extra__*", "Read"}})
	if err != nil {
		t.Fatal(err)
	}
	want, err := render(objectBinding{Methods: []string{"Extra__0", "Read", "Save"}})
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("contract selected different bindings: %v\n%s", err, got)
	}
	// Interface exclusions keep explicitly requested methods in both modes.
	for _, obj := range []objectBinding{
		{Interface: "Public", Exclude: []string{"On*"}, Methods: []string{"Extra__*", "Re*"}},
		{Methods: []string{"Extra__*", "Read", "Save"}},
	} {
		obj.ExcludeInterfaces = []string{"Readable"}
		if got, err := render(obj); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("lost selected method for %+v: %v\n%s", obj, err, got)
		}
	}
	for _, test := range []struct {
		obj  objectBinding
		want string
	}{
		{objectBinding{Interface: "Wrong"}, "Wrong.Save"},
		{objectBinding{Interface: "Document"}, "Document.OnLoad"},
		{objectBinding{Interface: "Document", Exclude: []string{"Missing"}}, "invalid exclusion"},
		{objectBinding{Interface: "Document", Exclude: []string{"*"}}, "no exported methods"},
		{objectBinding{Interface: "Document", Exclude: []string{"Save"}, Methods: []string{"Save"}}, "invalid exclusion"},
		{objectBinding{Interface: "Readable", Symbols: map[string]string{"Internal": "Unexpected"}}, "invalid symbol"},
		{objectBinding{Methods: []string{"Read"}, Exclude: []string{"OnLoad"}}, "requires an interface"},
		{objectBinding{Interface: "File"}, "method interface"},
		{objectBinding{Interface: "Optional"}, "non-generic"},
		{objectBinding{Methods: []string{"*"}, ExcludeInterfaces: []string{"Constraint"}}, "method interface"},
		{objectBinding{Interface: "Public", ExcludeInterfaces: []string{"Optional"}}, "non-generic"},
		{objectBinding{Interface: "Constraint"}, "method interface"},
	} {
		if _, err := render(test.obj); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%+v: got %v, want %s", test.obj, err, test.want)
		}
	}
}

func TestWildcardExcludeInterfacesAndSkipUnsupported(t *testing.T) {
	const path = "example.org/stage"
	pkg := checkPackage(t, path, `package stage
type SharedEvents interface {
	OnStart(func())
	OnClick(func())
}
type Actor interface {
	SharedEvents
	OnCloned(func())
	Move(float64)
}
type Unbound struct{}
type Stage struct{}
func (*Stage) OnStart(func())
func (*Stage) OnClick(func())
func (*Stage) OnEngineTick(float64)
func (*Stage) Play(string)
func (*Stage) Raw() Unbound
func (*Stage) SetMeta(map[string]any)
`, nil)
	imports := xgofront.Packages{path: pkg}
	m := manifest{Package: "host", Bindings: []packageBindings{{
		Path: path,
		Objects: map[string]objectBinding{
			"SharedEvents": {ScriptType: "events", Methods: []string{"On*"}},
			"Actor":        {ScriptType: "Sprite", Methods: []string{"On*"}, ExcludeInterfaces: []string{"SharedEvents"}},
			"Stage": {
				Methods:           []string{"*"},
				ExcludeInterfaces: []string{"SharedEvents"},
				Exclude:           []string{"OnEngine*"},
				SkipUnsupported:   true,
			},
		},
	}}}
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(got),
		"func (p *Sprite) OnCloned(a0 func())",
		"func (p *Stage) Play(a0 string)",
		"func (p *Stage) SetMeta(a0 map[string]any)",
		"ixgo2.HostMap[string, any](f, 1)",
	)
	rejectSource(t, string(got),
		"OnEngineTick",
		"func (p *Stage) Raw(",
		"func (p *Stage) OnStart(",
		"func (p *Sprite) OnStart(",
	)
	// Explicit unsupported method must still error even with skip_unsupported.
	bad := manifest{Package: "host", Bindings: []packageBindings{{
		Path: path,
		Objects: map[string]objectBinding{
			"Stage": {Methods: []string{"*", "Raw"}, SkipUnsupported: true},
		},
	}}}
	if _, err := bad.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "unsupported result") {
		t.Fatalf("expected error for explicit unsupported method, got %v", err)
	}
}

func TestAutoModeAndPackageFilters(t *testing.T) {
	const (
		corePath   = "example.org/auto/core"
		compatPath = "example.org/auto/compat"
		plainPath  = "example.org/auto/plain"
	)
	corePkg := checkPackage(t, corePath, `package core
type Key int64
type Mode string
type AliasName = string
type Color struct { R, G, B float64 }
type Options struct { Speed float64; Label AliasName }
type Status struct { M Mode; Ready bool }
type Unused struct { X int }
type Unbound struct { ch chan int }
type List struct { items []any }
type Engine struct{}

const Answer = 42
const IgnoredConst = 99
const BadComplex = 1i

func Add(a, b int) int
func MakeColor(r, g, b float64) Color
func GetStatus() Status
func KeyFrom(s string) Key
func NewList(items ...any) List
func CustomInSource() int
func ExcludedFunc() int
func UnsupportedFunc(u Unbound) Unused
func GenericFunc[T any](v T) T { return v }

func (l *List) Len() int
func (l *List) Append(v any)
func (l *List) At(i int) Unbound

func (e *Engine) Move(x float64, opt *Options)
func (e *Engine) OnTick(float64)
func (e *Engine) Raw() Unbound
`, nil)
	compatPkg := checkPackage(t, compatPath, `package compat
import "example.org/auto/core"
type List = core.List
type Color = core.Color
const Last = -1
func NewList(items ...any) List
func KeyFrom(s string) core.Key
func Helper(x int) int
`, xgofront.Packages{corePath: corePkg})
	plainPkg := checkPackage(t, plainPath, `package plain
func Double(x int) int
func Skip(ch chan int)
`, nil)

	imports := xgofront.Packages{corePath: corePkg, compatPath: compatPkg, plainPath: plainPkg}
	root := fstest.MapFS{
		"custom.go": {Data: []byte("package core\nfunc CustomInSource() int { return 7 }\nfunc (l *List) At(i int) int { return i }\n")},
	}
	pkgDirs := map[string]fs.FS{
		compatPath: fstest.MapFS{
			"helper.go": {Data: []byte("package compat\nfunc Helper(x int) int { return x + 1 }\n")},
		},
	}
	m := manifest{
		Package: "host",
		Bindings: []packageBindings{
			{
				Path:      corePath,
				Auto:      true,
				Exclude:   []string{"ExcludedFunc", "IgnoredConst"},
				Sources:   []string{"custom.go"},
				Scalars:   map[string]string{"Key": "int"},
				UnwrapAny: true,
				Objects: map[string]objectBinding{
					"List":   {Value: true, Mutating: []string{"Append"}},
					"Engine": {Resolve: "resolveEngine", Exclude: []string{"On*"}},
				},
			},
			{
				Path:        compatPath,
				Auto:        true,
				UnwrapAny:   true,
				SourceFiles: []string{"helper.go"},
			},
			{
				Path: plainPath,
				Auto: true,
			},
		},
	}
	got, err := m.generateBindingsWithDirs(imports, root, pkgDirs)
	if err != nil {
		t.Fatal(err)
	}
	// Calling generateBindingsWithDirs twice on the same manifest must be deterministic.
	again, err := m.generateBindingsWithDirs(imports, root, pkgDirs)
	if err != nil || !bytes.Equal(got, again) {
		t.Fatalf("auto generation not repeatable: %v", err)
	}
	wantSource(t, string(got),
		"type Key = int",
		"type Mode = string",
		"type AliasName = string",
		"type Color struct",
		"type Options struct",
		"type Status struct",
		"func (v *Options) XgoNative() any",
		"func (v Color) XgoNative() any",
		"const Answer = 42",
		`"example.org/auto/core.Add"`,
		"func MakeColor(",
		"func GetStatus() Status",
		"func KeyFrom(a0 string) int",
		"func NewList(a0 ...any) List",
		"func (p *List) Len() int",
		"func (p *List) Append(a0 any)",
		"func (p *Engine) Move(a0 float64, a1 *Options)",
		"type List = core.List",
		"type Color = core.Color",
		"const Last = -1",
		"return core.XgoWrapList(XgoNewList(ixgenArguments(a0)))",
		"core.KeyFrom",
		`"example.org/auto/compat.XgoKeyFrom"`,
		`"example.org/auto/plain.Double"`,
	)
	rejectSource(t, string(got),
		"type Unused struct",
		"ExcludedFunc",
		"IgnoredConst",
		"BadComplex",
		"UnsupportedFunc",
		"GenericFunc",
		"XgoCustomInSource",
		"XgoListAt",
		"OnTick",
		"func (p *Engine) Raw(",
		`"example.org/auto/compat.Helper"`,
		`"example.org/auto/plain": ixgo2.SourcePackage`,
		`"example.org/auto/plain.Skip"`,
	)

	// Non-auto package exclude and skip_unsupported with wildcards.
	m2 := manifest{
		Package: "host",
		Bindings: []packageBindings{{
			Path:            plainPath,
			Names:           []string{"*"},
			SkipUnsupported: true,
		}},
	}
	if got2, err := m2.generateBindings(imports, nil); err != nil || !bytes.Contains(got2, []byte(`"example.org/auto/plain.Double"`)) || bytes.Contains(got2, []byte("Skip")) {
		t.Fatalf("wildcard skip_unsupported failed: %v\n%s", err, got2)
	}

	// Validation errors.
	for _, bad := range []struct {
		group packageBindings
		want  string
	}{
		{packageBindings{Path: plainPath, Exclude: []string{"Double"}}, "exclude requires auto or a wildcard"},
		{packageBindings{Path: plainPath, SkipUnsupported: true, Names: []string{"Double"}}, "skip_unsupported requires auto or a wildcard"},
		{packageBindings{Path: corePath, Auto: true, Exclude: []string{"NoSuchName"}}, "invalid exclusion"},
		{packageBindings{Path: corePath, Auto: true, Names: []string{"Add"}, Exclude: []string{"Add"}}, "invalid exclusion"},
		{packageBindings{Path: corePath, Auto: true, Records: []string{"*Options"}, Exclude: []string{"Options"}}, "invalid exclusion Options"},
		{packageBindings{Path: corePath, Names: []string{"Make*"}, Literals: []string{"Answer"}, Exclude: []string{"Answer"}}, "invalid exclusion Answer"},
		{packageBindings{Path: corePath, Names: []string{"Make*"}, Exclude: []string{"Add"}}, "invalid exclusion Add"},
		{packageBindings{Path: corePath, Auto: true, Names: []string{"UnsupportedFunc"}}, "unsupported"},
	} {
		if _, err := (manifest{Package: "host", Bindings: []packageBindings{bad.group}}).generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%+v: got %v, want %q", bad.group, err, bad.want)
		}
	}
}
