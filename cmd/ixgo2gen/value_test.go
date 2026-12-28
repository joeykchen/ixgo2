package main

import (
	"bytes"
	"go/token"
	"go/types"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Generate both sides of each boundary from the same Go signature. A
// reflected call may support more shapes than a generated static adapter.
func TestStaticSlotParity(t *testing.T) {
	scalars := []reflect.Type{
		reflect.TypeFor[bool](), reflect.TypeFor[string](), reflect.TypeFor[byte](),
		reflect.TypeFor[rune](), reflect.TypeFor[int](), reflect.TypeFor[uint16](),
		reflect.TypeFor[float32](), reflect.TypeFor[float64](), reflect.TypeFor[complex64](),
		reflect.TypeFor[any](), reflect.TypeFor[error](),
	}
	check := func(fn reflect.Type) {
		t.Helper()
		tv, err := types.Eval(token.NewFileSet(), nil, token.NoPos, fn.String())
		if err != nil {
			t.Fatal(err)
		}
		sig := tv.Type.(*types.Signature)
		genErr := newGenerator().emitFunction(sig, "example.Call", "host.Call", functionOptions{})
		spec := ixgo2.HostSpec{GoFunc: reflect.Zero(fn).Interface(), Invoke: func(ixgo2.CallFrame) {}}
		decls, err := compiler.FuncSignatures(ixgo2.Bindings{"Call": spec})
		if (genErr == nil) != (err == nil) || err == nil && !types.Identical(sig, decls["Call"]) {
			t.Errorf("%s: generator %v, compiler %v (%v)", fn, genErr, decls["Call"], err)
		}
	}
	roundTrip := func(typ reflect.Type) {
		tuple := []reflect.Type{typ}
		fn := reflect.FuncOf(tuple, tuple, false)
		check(fn)
		check(reflect.FuncOf([]reflect.Type{fn}, nil, false))
	}
	for _, typ := range scalars {
		roundTrip(typ)
		roundTrip(reflect.SliceOf(typ))
		roundTrip(reflect.ArrayOf(2, typ))
		for _, elem := range scalars {
			roundTrip(reflect.MapOf(typ, elem))
		}
	}
	roundTrip(reflect.TypeFor[[][]int]())
	roundTrip(reflect.TypeFor[chan int]())
	roundTrip(reflect.TypeFor[*int]())
}

func TestInferredWritebacks(t *testing.T) {
	const path = "example.org/buffer"
	const src = `package buffer
type Buffer struct { size int; fixed [2]int; data []int; ready bool }
func NewBuffer() Buffer { return Buffer{} }
func (p *Buffer) CopyFrom(q *Buffer) { *p = *q }
func (p *Buffer) Snapshot() int { q := *p; return q.size }
func (p *Buffer) Copy() Buffer { return (*p) }
func (p *Buffer) Rewrite(src []Buffer) { for _, *p = range src {} }
func (p *Buffer) Expose() { change(&(*p)) }
func (p *Buffer) Indirect() { (*p).grow() }
func (p *Buffer) grow() { p.size++ }
func (p *Buffer) Grow() { p.grow() }
func (p *Buffer) sizeOf() int { return p.size }
func (p *Buffer) Len() int { return p.sizeOf() }
func (p *Buffer) At(i int) int { if p.ready { return p.fixed[i] }; return -p.size }
func (p *Buffer) Update(i int) { update(&p.fixed[i]) }
func (p *Buffer) Put(i int) { (p.fixed)[i] = p.fixed[0] }
func (p *Buffer) Empty() bool { return !p.ready }
func (p *Buffer) Reset() { clear(p.fixed[:]) }
func (p *Buffer) Array(i int) { p.fixed[i]++ }
func (p *Buffer) Slice(i int) { p.data[i]++ }
func change(*Buffer)
func update(*int)
func (p *Buffer) Pass() { change(p) }
func (p *Buffer) Address() { update(&p.size) }
func (p *Buffer) Recur(n int) { if n > 0 { p.Recur(n-1) } }
func (p Buffer) Local() { p.size++ }

type Record struct{ Public int }
func NewRecord() Record
func (*Record) CopyFrom(*Record)
type Store struct{ data []int }
func NewStore() *Store
func (*Store) CloneFrom(*Store)
type Gauge struct{ size int }
func NewGauge() Gauge
func (*Gauge) Merge(*Gauge)
type Pair struct{ size int }
func NewPair() Pair
func (*Pair) InitFrom(*Pair)
func (*Pair) CopyFrom(*Pair)
`
	pkg := checkPackage(t, path, src, nil)
	files := fstest.MapFS{"api.go": {Data: []byte(src)}}
	check := func(want string) {
		exports := packageExports(path, files, "api.go")
		t.Helper()
		g := packageBindings{Path: path}
		new(classExport).inferValues(pkg, &g, exports, nil)
		if len(g.Objects) != 1 {
			t.Fatalf("expected only Buffer, got %+v", g.Objects)
		}
		b := g.Objects["Buffer"]
		if !b.Value || b.Clone != "CopyFrom" || strings.Join(b.Mutating, " ") != want {
			t.Fatalf("got %+v, want CopyFrom and writebacks %q", b, want)
		}
	}
	// Copies consume the value. Indirect takes the address of *p implicitly.
	// Slice elements share storage. Array elements belong to the receiver.
	check("Address Array CopyFrom Expose Grow Indirect Pass Put Recur Reset Rewrite Update")
	delete(files, "api.go")
	check("Address Array At Copy CopyFrom Empty Expose Grow Indirect Len Pass Put Recur Reset Rewrite Slice Snapshot Update")
}

func TestInferredPayload(t *testing.T) {
	const path = "example.org/cells"
	const box = `
type Box struct{ item any }
func NewBox(v any) Box {
	if b, ok := v.(Box); ok { return b }
	return Box{v}
}
func (b Box) Raw() any { return b.item }
func (b *Box) Set(v any) { if b != nil { *b = NewBox(v) } }
`
	for _, body := range []string{
		box,
		strings.Replace(box, "return b.item", "return nil", 1),
		strings.Replace(box, "Box{v}", "Box{effect()}", 1),
		strings.Replace(box, "return b }", "return Box{b} }", 1),
		strings.NewReplacer("Set(v any)", "Set(any)", "NewBox(v)", "NewBox(effect())").Replace(box),
		strings.Replace(box, "if b != nil { *b = NewBox(v) }", "*b = NewBox(v)", 1),
		box + strings.ReplaceAll(box, "Box", "Other"),
	} {
		src := "package cells\nfunc effect() any\n" + body
		pkg := checkPackage(t, path, src, nil)
		files := fstest.MapFS{"api.go": {Data: []byte(src)}}
		g := packageBindings{Path: path}
		new(classExport).inferValues(pkg, &g, packageExports(path, files, "api.go"), nil)
		obj := g.Objects["Box"]
		if !obj.Value || (obj.Payload == "Raw") != (body == box) {
			t.Errorf("unexpected binding %+v for %s", obj, body)
		}
	}
}

func TestInferredPayloadHelpers(t *testing.T) {
	const path = "example.org/cells"
	const src = `package cells
type Cell struct{ item any }
type Alias = Cell
func NewCell(x any) Cell { return box(read(x)) }
func box(x any) Cell { return Cell{item:x} }
func (v Cell) Raw() any { return v.item }
func (v *Cell) Set(x any) { if v == nil { return }; v.item = read(x) }
func read(x any) any { if c, ok := x.(Cell); ok { return c.Raw() }; return x }
func change(x any) any { return 0 }
`
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{"helpers", "", "", true},
		{"alias", "x.(Cell)", "x.(Alias)", true},
		{"plain literal", "Cell{item:x}", "Cell{x}", true},
		{"guarded", "if v == nil { return }; v.item = read(x)", "if v != nil { v.item = read(x) }", true},
		{"replace", "v.item = read(x)", "*v = NewCell(x)", true},
		{"pointer", "x.(Cell)", "x.(*Cell)", false},
		{"interface", "x.(Cell)", "x.(interface{ Raw() any })", false},
		{"twice", "box(read(x))", "box(read(read(x)))", false},
		{"constructor effect", "return box", "change(x); return box", false},
		{"store effect", "item:x", "item:change(x)", false},
		{"getter effect", "return v.item", "return change(v.item)", false},
		{"ok effect", "return c.Raw()", "return change(c.Raw())", false},
		{"miss effect", "return x", "return change(x)", false},
		{"setter effect", "v.item = read(x)", "v.item = read(x); change(x)", false},
		{"setter mismatch", "v.item = read(x)", "v.item = change(x)", false},
		{"inverted", "v == nil", "v != nil", false},
		{"unguarded", "if v == nil { return }; ", "", false},
		{"shadow nil", "type Alias = Cell", "var nil = &Cell{}", false},
		{"variadic", "box(x any)", "box(x ...any)", false},
		{"generic", "box(x any)", "box[T any](x T)", false},
		{"indirect", "func read(x any)", "var read = func(x any)", false},
		{"no source", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(src, tc.old, tc.replacement, 1)
			pkg := checkPackage(t, path, body, nil)
			files := fstest.MapFS{"api.go": {Data: []byte(body)}}
			if tc.name == "no source" {
				delete(files, "api.go")
			}
			g := packageBindings{Path: path}
			new(classExport).inferValues(pkg, &g, packageExports(path, files, "api.go"), nil)
			if obj := g.Objects["Cell"]; !obj.Value || (obj.Payload == "Raw") != tc.want {
				t.Fatalf("unexpected binding %+v for %s", obj, body)
			}
		})
	}
}

func TestCompoundAssignment(t *testing.T) {
	const src = `package cells
type Count int
func NewCount(v int) Count { return Count(v) }
func (p *Count) Set(v int) { if p != nil { *p += NewCount(v) } }
`
	files := fstest.MapFS{"api.go": {Data: []byte(src)}}
	exports := packageExports("cells", files, "api.go")
	set := exports.valueDecls("cells")["Count.Set"]
	if set.FuncDecl == nil || set.replaces("NewCount", "") {
		t.Fatal("expected Count.Set to preserve the compound assignment")
	}
}

func TestValueObjectMethods(t *testing.T) {
	const (
		internalPath = "example.org/coll/internal/store"
		publicPath   = "example.org/coll"
	)
	internalPkg := checkPackage(t, internalPath, `package store
type List struct{ items []any }
func (l *List) Len() int
func (l *List) Count() uint32
func (l *List) Contains(any) bool
func (l *List) Set(int, any)
func (l *List) Append(any)
func (l *List) Delete(int)
func (l *List) Pop() any
`, nil)
	publicPkg := checkPackage(t, publicPath, `package coll
import "example.org/coll/internal/store"
type List = store.List
`, xgofront.Packages{internalPath: internalPkg})
	imports := xgofront.Packages{internalPath: internalPkg, publicPath: publicPkg}
	m := newManifest("host", packageBindings{
		Path: publicPath,
		Objects: map[string]objectBinding{
			"List": {
				Value:    true,
				Methods:  []string{"*"},
				Mutating: []string{"Append", "Delete", "Pop"},
				Unwrap:   "unwrapItem",
			},
		},
	})
	g := newGenerator()
	got, err := g.generateBindings(m, testIndex(imports), nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte(internalPath)) {
		t.Fatalf("generated code leaked internal package:\n%s", got)
	}
	wantSource(t, string(got),
		"func (p List) XgoNative() any",
		"func XgoWrapList(v any) List",
		"p.native = XgoListAppend(p.native, unwrapItem(a0))",
		"p.native = XgoListDelete(p.native, a0)",
		"func (p *List) Pop() any",
		"p.native = xgoNext",
		"XgoListSet(p.native, a0, unwrapItem(a1))",
		"ixgo2.ValueUpdate(func(recv coll.List, v any) coll.List { recv.Append(v); return recv })",
		"ixgo2.ValueQuery(func(recv coll.List, v any) bool { return recv.Contains(v) })",
		"ixgo2.ValueGetter(func(recv coll.List) int { return recv.Len() }, ixgo2.CallFrame.SetInt)",
		"f.SetInt(0, int(recv.Count()))",
		"func(a0 any, a1 int, a2 any) { recv := ixgenHandle[coll.List](a0); recv.Set(a1, a2) }",
	)

	// The image uses one direct value method. Drop the other function
	// literals as well as adapters that use HostFunc.
	g.image.Hosts = map[string]bool{publicPath + ".XgoListAppend": true}
	trimmed, err := g.finishBindings(bytes.NewBuffer(got))
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(trimmed), `"example.org/coll.XgoListAppend"`)
	rejectSource(t, string(trimmed), `"example.org/coll.XgoListContains"`, `"example.org/coll.XgoListSet"`, `"example.org/coll.XgoListPop"`)
}

func TestValueResolver(t *testing.T) {
	const path = "example.org/units"
	pkg := checkPackage(t, path, `package units
	type Distance struct{ meters int }
	func (Distance) Read() int
	func (Distance) LongerThan(any) bool
	func (*Distance) Reset()
	func (*Distance) Increase(any)
	`, nil)
	m := newManifest("host", packageBindings{
		Path: path, Auto: true,
		Objects: map[string]objectBinding{
			"Distance": {Value: true, Resolve: "distanceOf", Mutating: []string{"Increase", "Reset"}},
		},
	})
	source, err := m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Both ordinary call frames and direct functions must reconstruct the
	// receiver. Only methods with pointer receivers need an addressable value.
	s := strings.Join(strings.Fields(string(source)), " ")
	wantSource(t, s,
		"func (p Distance) Read() int",
		"func (p Distance) LongerThan(a0 any) bool",
		"func (p *Distance) Reset()",
		"func (p *Distance) Increase(a0 any)",
		"f.SetAny(0, distanceOf(f.Any(0)))",
		"recv := distanceOf(f.Any(0)) f.SetInt(0, recv.Read())",
		"recv := distanceOf(a0); return recv.LongerThan(a1)",
		"recv := distanceOf(a0); recv.Increase(a1); return recv",
		"recv := distanceOf(a0); recv.Reset(); return recv",
	)
	// A host may use the same name as a generated direct-call parameter.
	m.Bindings[0].Objects["Distance"] = objectBinding{Value: true, Resolve: "a1", Methods: []string{"LongerThan"}}
	source, err = m.generateBindings(xgofront.Packages{path: pkg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source), "recv := a1(a0); return recv.LongerThan(ixgenArg1)") {
		t.Errorf("direct call shadows the resolver: %s", source)
	}
}

func TestValueAliasResolvers(t *testing.T) {
	const path = "example.org/units"
	imports := xgofront.Packages{path: checkPackage(t, path, `package units
		type Distance struct{ meters int }
		type Length = Distance
		func (Distance) Read() int
	`, nil)}
	for _, tc := range []struct{ distance, length string }{
		{"", ""}, {"distanceOf", "distanceOf"},
		{"", "lengthOf"}, {"distanceOf", ""}, {"distanceOf", "lengthOf"},
	} {
		m := newManifest("host", packageBindings{
			Path: path, Auto: true,
			Objects: map[string]objectBinding{
				"Distance": {Value: true, Resolve: tc.distance},
				"Length":   {Value: true, Resolve: tc.length},
			},
		})
		_, err := m.generateBindings(imports, nil)
		if tc.distance == tc.length {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "units.Length: conflicting resolver for example.org/units.Distance") {
			t.Errorf("resolvers %q and %q: expected conflict naming both types, got %v", tc.distance, tc.length, err)
		}
	}
}

func TestValueArgsResultsAliasesUnwrapAndSourceFiles(t *testing.T) {
	const (
		corePath   = "example.org/core"
		compatPath = "example.org/core/compat"
	)
	corePkg := checkPackage(t, corePath, `package core
type List struct{ items []any }
func NewList(items ...any) List
func (l *List) Init(items ...any)
func (l *List) InitFrom(other *List)
func Equal(a, b any) bool
`, nil)
	compatPkg := checkPackage(t, compatPath, `package compat
import "example.org/core"
type List = core.List
const Last = -1
func NewList(items ...any) List
func Equal(a, b any) bool
func ListIndex(v any) int
`, xgofront.Packages{corePath: corePkg})

	imports := xgofront.Packages{corePath: corePkg, compatPath: compatPkg}
	index := testIndex(imports)
	index.Dirs[compatPath] = fstest.MapFS{
		"helper.go": {Data: []byte("package compat\nfunc Helper(x int) int { return x + 1 }\n")},
	}
	m := newManifest("host",
		packageBindings{
			Path:      corePath,
			Names:     []string{"NewList", "Equal"},
			UnwrapAny: true,
			Unwrap:    "rawVal",
			Objects: map[string]objectBinding{
				"List": {
					Value:    true,
					Methods:  []string{"Init", "InitFrom"},
					Mutating: []string{"Init", "InitFrom"},
					Unwrap:   "rawVal",
				},
			},
		},
		packageBindings{
			Path:        compatPath,
			Names:       []string{"NewList", "Equal", "ListIndex"},
			Literals:    []string{"*"},
			Aliases:     []string{"List"},
			UnwrapAny:   true,
			Unwrap:      "core.rawVal",
			SourceFiles: []string{"helper.go"},
		},
	)
	got, err := newGenerator().generateBindings(m, index, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(got), "func ixgenArguments(") != 1 || strings.Count(string(got), "ixgenSliceHelper") != 3 {
		t.Fatalf("expected one slice helper shared by two package sources:\n%s", got)
	}
	wantSource(t, string(got),
		"func ixgenArguments(items []any) []any",
		"func (p *List) XgoAddress() any",
		"return XgoWrapList(XgoNewList(ixgenArguments(a0)))",
		"return XgoEqual(rawVal(a0), rawVal(a1))",
		"ixgo2.HostPredicate(core.Equal)",
		"p.native = XgoListInit(p.native, ixgenArguments(a0))",
		"XgoListInitFrom(p.XgoAddress(), a0.XgoAddress())",
		"recv.InitFrom(ixgo2.ValuePointer(f, 1, ixgenHandle[core.List], nil))",
		"type List = core.List",
		"const Last = -1",
		"return core.XgoWrapList(XgoNewList(ixgenArguments(a0)))",
		"return XgoEqual(core.rawVal(a0), core.rawVal(a1))",
		"ixgo2.HostPredicate(compat.Equal)",
		"return XgoListIndex(core.rawVal(a0))",
		`"helper.go":`,
		"func Helper(x int) int",
	)
}
