package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestGeneratedRecordsAndScalarFunctions(t *testing.T) {
	const path = "example.org/geom"
	pkg := checkPackage(t, path, `package geom
type Mode string
type Key int64
type Color struct {
	R, G, B, A float64
}
type Options struct {
	Speed float64
	Label string
}
type Status struct {
	Mode Mode
	Done bool
	Tick int64
}
type Unexported struct {
	x int
}
type Nested struct {
	C Color
}
func MakeColor(r, g, b, a float64) Color
func CurrentStatus() (Status, error)
func LookupKey(name string) Key
func Last(keys ...Key) Key
type Painter struct{}
func (*Painter) SetColor(Color)
func (*Painter) Move(*Options)
`, nil)
	imports := xgofront.Packages{path: pkg}
	m := newManifest("host", packageBindings{
		Path:    path,
		Names:   []string{"MakeColor", "CurrentStatus", "LookupKey", "Last"},
		Scalars: map[string]string{"Mode": "string", "Key": "int"},
		Records: []string{"Color", "*Options", "Status"},
		Objects: map[string]objectBinding{
			"Painter": {Methods: []string{"SetColor", "Move"}},
		},
	})
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := m.generateBindings(imports, nil); err != nil || !bytes.Equal(got, again) {
		t.Fatalf("unstable output: %v", err)
	}
	wantSource(t, string(got),
		`ixgo2.NativeRecord{Pack: "XgoRecordColor"`,
		`ixgo2.NativeRecord{Pack: "XgoRecordOptions"`,
		`ixgo2.NativeRecord{Pack: "XgoRecordStatus"`,
		`Fields: []string{"R", "G", "B", "A"}`,
		`Fields: []string{"Speed", "Label"}, Pointer: true`,
		`Fields: []string{"Mode", "Done", "Tick"}`,
		`Inputs: []string{"Color"}, Names: []string{"SetColor"}`,
		`Inputs: []string{"*Options"}, Names: []string{"Move"}`,
		"func MakeColor(a0 float64, a1 float64, a2 float64, a3 float64) Color",
		"func CurrentStatus() (Status, error)",
		`"example.org/geom.LookupKey"`,
		"ixgo2.HostFunc[func(string) int]",
		`"example.org/geom.Last"`, "ixgo2.HostFunc[func(...int) int]",
		"geom.Last(ixgenSlice", "ixgo2.HostSlice[int](f, 0))...)",
		"ixgenHandle[geom.Color](f.Any(1))",
		"ixgenHandle[*geom.Options](f.Any(1))",
		"f.SetInt(0, int(geom.LookupKey(f.String(0))))",
	)

	rejectSource(t, string(got), "type Color struct", "func (v *Options) XgoNative", "func (p *Painter) Move", "func (p *Painter) SetColor",
		"func LookupKey(", "XgoLookupKey", "func Last(", "XgoLast")

	for _, tc := range []struct {
		want  string
		group packageBindings
	}{
		{"unused record", packageBindings{Path: path, Records: []string{"Color"}}},
		{"exported non-embedded", packageBindings{Path: path, Records: []string{"Unexported"}}},
		{"unsupported record field", packageBindings{Path: path, Records: []string{"Nested"}}},
		{"duplicate record", packageBindings{Path: path, Records: []string{"Color", "*Color"}}},
		{"non-generic struct", packageBindings{Path: path, Records: []string{"Key"}}},
	} {
		bad := newManifest("host", tc.group)
		if _, err := bad.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want substring %q", tc.want, err, tc.want)
		}
	}
}

func TestAliasedRecordAndCrossPackageScalar(t *testing.T) {
	const (
		internalPath = "example.org/app/internal/state"
		publicPath   = "example.org/app"
		compatPath   = "example.org/app/compat"
	)
	internalPkg := checkPackage(t, internalPath, `package state
type Mode string
type Snapshot struct {
	Mode Mode
	Tick int64
}
`, nil)
	publicPkg := checkPackage(t, publicPath, `package app
import "example.org/app/internal/state"
type Mode = state.Mode
type Snapshot = state.Snapshot
type Key int32
func Current() Snapshot
func Apply(*Snapshot)
`, xgofront.Packages{internalPath: internalPkg})
	compatPkg := checkPackage(t, compatPath, `package compat
import "example.org/app"
func ParseKey(name string) app.Key
func FormatKey(k app.Key) string
func XgoParseKey()
`, xgofront.Packages{internalPath: internalPkg, publicPath: publicPkg})

	imports := xgofront.Packages{internalPath: internalPkg, publicPath: publicPkg, compatPath: compatPkg}
	m := newManifest("host",
		packageBindings{
			Path:    publicPath,
			Names:   []string{"Current", "Apply"},
			Scalars: map[string]string{"Mode": "string", "Key": "int"},
			Records: []string{"*Snapshot"},
		},
		packageBindings{
			Path:  compatPath,
			Names: []string{"ParseKey", "FormatKey"},
		},
	)
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte(internalPath)) {
		t.Fatalf("generated code leaked internal package:\n%s", got)
	}
	wantSource(t, string(got),
		`ixgo2.NativeRecord{Pack: "XgoRecordSnapshot"`,
		"func Current() Snapshot",
		"func Apply(a0 *Snapshot)",
		"ixgenHandle[*app.Snapshot](f.Any(0))",
		"Mode: app.Mode(f.String(0))",
		`"example.org/app/compat.ParseKey"`, `"example.org/app/compat.FormatKey"`,
		"f.SetInt(0, int(compat.ParseKey(f.String(0))))",
		"f.SetString(0, compat.FormatKey(app.Key(f.Int(0))))",
	)
	rejectSource(t, string(got), "XgoParseKey", "XgoFormatKey", "package compat")
}

// Explicit aliases keep the canonical scalar width and record spelling
// even when their names sort before the automatically discovered types.
func TestExplicitAliasesWithAuto(t *testing.T) {
	const path = "example.org/log"
	pkg := checkPackage(t, path, `package log
	type Number uint16
	type Count = Number
	type Entry struct{ N Number }
	type Alias = Entry
	func Read(Count) Alias
	`, nil)
	m := newManifest("host", packageBindings{
		Path: path, Auto: true,
		Scalars: map[string]string{"Number": "int"},
		Aliases: []string{"Count", "Alias"},
	})
	src, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"type Number = int", "type Count = Number",
		`ixgo2.NativeRecord{Pack: "XgoRecordEntry"`, "type Alias = Entry",
		"func Read(a0 int) Entry",
	} {
		if strings.Count(string(src), want) != 1 {
			t.Errorf("expected one %q in %s", want, src)
		}
	}
}

func TestAutoRecordIdentity(t *testing.T) {
	const path = "example.org/data"
	pkg := checkPackage(t, path, `package data
		type Entry = struct{ N int }
		type Row = struct{ N int }
		func Make() struct{ N int }
		func Read(*struct{ N int }) int
		func Invalid(struct{ N int }, chan int)
		func InvalidResult() *Entry
		func Ping() int
	`, nil)
	imports := xgofront.Packages{path: pkg}
	m := newManifest("host", packageBindings{Path: path, Auto: true})
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkAdapterSource(t, src, imports)
	wantSource(t, string(src), "func Make() Entry", "func Read(a0 *Entry) int", "type Row = Entry")
	rejectSource(t, string(src), "XgoRecordRow", "Invalid")

	// An explicit pointer grant owns the spelling, even if another alias sorts first.
	m.Bindings[0].Records = []string{"*Row"}
	src, err = m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "type Entry = Row", "func Read(a0 *Row) int", "func Make() Row")
	m.Bindings[0] = packageBindings{Path: path, Records: []string{"*Entry"}, Aliases: []string{"Row"}, Names: []string{"Read"}}
	src, err = m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "type Row = Entry")
	m.Bindings[0] = packageBindings{Path: path, Records: []string{"Entry", "Row"}}
	if _, err = m.generateBindings(imports, nil); err == nil || !strings.Contains(err.Error(), "already bound as Entry") {
		t.Fatalf("ambiguous record grants: %v", err)
	}
}

func TestAutoRecordGroups(t *testing.T) {
	const first, second = "example.org/a", "example.org/b"
	imports := xgofront.Packages{
		first:  checkPackage(t, first, "package a; type A = struct{ N int }; func Load(*A) A", nil),
		second: checkPackage(t, second, "package b; type B = struct{ N int }; func Save(B)", nil),
	}
	groups := []packageBindings{{Path: first, Auto: true}, {Path: second, Auto: true}}
	for range 2 {
		m := newManifest("host", groups...)
		src, err := m.generateBindings(imports, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSource(t, string(src), "func Load(a0 *A) A", "func Save(a0 B)")
		groups[0], groups[1] = groups[1], groups[0]
	}
}
