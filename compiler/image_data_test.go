package compiler

import (
	"bytes"
	"go/token"
	"math"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
)

func TestImageAggregateGlobals(t *testing.T) {
	const src = `package main
 import "lib"
 type Item struct{ N int; More struct{ V int } }
 var row Item
 var nums [4]int
 var empty [0]byte
 var large [100000]uint16
 var refs [2]*int
 var callbacks [2]func()
 func init(){row.N=10;nums[0]=20;large[99999]=9}
 func Run()int{
 row.More.V++
 nums[0]++
 if row.N!=10||len(empty)!=0||refs[1]!=nil||callbacks[1]!=nil{panic("bad zero")}
 return row.N+row.More.V+nums[0]+int(large[99999])+lib.Next()
 }`
	checkAggregateCopies(t, src, engine.Bindings{"lib": engine.SourcePackage{"lib.go": `package lib
 var a [2]int
 var r struct{N int}
 func Next()int{a[1]++;r.N++;return a[1]+r.N}
 `}}, 43, 47)
}

func TestImageNestedArrays(t *testing.T) {
	const src = `package main
 type Child struct{ Head struct{}; Values [2]int }
 type Row struct{ ID int;Children [2]Child; Flags [0]uint16 }
 var rows [128]Row
 var cell Row
 var empty [0]Row
 func Run() int{
  a:=rows[127];a.ID++
  child:=a.Children[0]
  child.Values[1]+=20
  a.Children[0]=child;rows[127]=a
  cell.ID++
  if rows[0].ID!=0||a.Children[1].Values[1]!=0||len(empty)!=0{panic("array alias")}
  return cell.ID+rows[127].ID+rows[127].Children[0].Values[1]
 }`
	checkAggregateCopies(t, src, nil, 22, 44)
}

func checkAggregateCopies(t *testing.T, src string, h engine.Bindings, wants ...int) {
	t.Helper()
	p, err := Compile("main.go", src, h)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wire, e := runtime.MarshalBytecode(p)
		if e != nil {
			t.Fatal(e)
		}
		if len(wire) > 32000 {
			t.Fatalf("serialized array payload: %d bytes", len(wire))
		}
		p, err = runtime.LoadBytecode(wire)
		if err != nil {
			t.Fatal(err)
		}
		clear(wire)
		for range 2 {
			i, e := p.New()
			if e != nil {
				t.Fatal(e)
			}
			f, e := i.Bind("Run")
			if e != nil {
				t.Fatal(e)
			}
			for _, want := range wants {
				v, e := f.Call()
				if e != nil || v.Int() != want {
					t.Fatal(v, e)
				}
			}
		}
	}
}

func TestImageReplAggregateOrder(t *testing.T) {
	r := NewRepl(runtime.Bindings{"lib": runtime.SourcePackage{"lib.go": "package lib; var A [1]int"}})
	for _, src := range []string{"var a [2]int", `import _ "lib"`} {
		if _, _, err := r.Eval(src); err != nil {
			t.Fatal(err)
		}
	}
	p := r.Program()
	before := slices.Clone(engine.CodeOf(p).Aggregates)
	q, err := reloadProgram(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(engine.CodeOf(q).Aggregates) != 2 || !reflect.DeepEqual(before, engine.CodeOf(p).Aggregates) {
		t.Fatal("lost a template or reordered the live program")
	}
}

func TestImageBadAggregate(t *testing.T) {
	rec := engine.ImageAggregate{Kind: engine.Structure, Record: engine.ImageRecord{{Index: 0, Width: 0}}}
	arr := engine.ImageAggregate{Kind: engine.ArrayOf(engine.Integer, 0)}
	reject := func(vars []bytecode.Variable[engine.Kind], rows ...engine.ImageAggregate) {
		t.Helper()
		img := image.Program{Target: "js/wasm", Globals: 1, Variables: vars, Aggregates: rows}
		data, e := image.Encode(token.NewFileSet(), &img)
		if e != nil {
			t.Fatal(e)
		}
		if p, e := runtime.LoadBytecode(data); p != nil || e == nil {
			t.Fatal(rows)
		}
	}
	reject(nil, rec, arr)
	reject(nil, engine.ImageAggregate{Index: 1, Kind: engine.Structure, Record: rec.Record})
	reject(nil, engine.ImageAggregate{Kind: engine.Structure})
	reject(nil, engine.ImageAggregate{Kind: engine.Integer})
	reject(nil, engine.ImageAggregate{Kind: engine.ArrayOf(engine.Integer, engine.MaxElements+1)})
	reject(nil, engine.ImageAggregate{Kind: arr.Kind, Record: rec.Record})
	reject(nil, engine.ImageAggregate{Kind: engine.ArrayOf(engine.Structure, 1)})
	reject(nil, engine.ImageAggregate{Kind: engine.ArrayOf(engine.Structure, engine.MaxSlots), Record: engine.ImageRecord{{Width: 1}}})

	globals := []bytecode.Variable[engine.Kind]{{Name: "A", Index: 0, Kind: engine.ArrayOf(engine.Integer, 2)}}
	reject(globals)
	reject(globals, arr)
	reject(globals, rec)
	reject(globals, engine.ImageAggregate{Kind: engine.ArrayOf(engine.Floating, 2)})
}

// Imported globals need their own layouts, even when two zero-length
// arrays have the same empty VM backing store and no published name.
func TestImportedGlobalLayouts(t *testing.T) {
	p, err := Compile("main.go", `package main
 import "example.org/data"
 func Run()int{return data.Size()}`, engine.Bindings{"example.org/data": engine.SourcePackage{"data.go": `package data
 type Item struct{ V int }
 var rows [0]Item
 var grid [0][2]int
 var maps [0]map[int]int
 var ptrs [0]*int
 func Size()int{return len(rows)+len(grid)+len(maps)+len(ptrs)}`}})
	if err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		want := map[engine.Kind]bool{engine.Structure: true, engine.ArrayKind: true, engine.ReferenceKind: true, engine.PointerKind: true}
		for _, g := range engine.CodeOf(p).Aggregates {
			delete(want, g.Kind.ArrayElem())
		}
		if len(want) != 0 {
			t.Fatalf("round %d: lost layouts %v", round, want)
		}
		data, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		p, err = runtime.LoadBytecode(data)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestImageEmbedded(t *testing.T) {
	const src = `package main
import "embed"
//go:embed dir/a
var label string
//go:embed dir/a
var data []byte
//go:embed dir/empty
var empty []byte
//go:embed dir
var tree embed.FS
var startup,_ = tree.ReadFile("dir/sub/b")
func Run()string{
  b,err:=tree.ReadFile("dir/sub/b")
  _,e:=tree.ReadFile("dir/sub")
  if empty==nil||len(empty)!=0||err!=nil||e.Error()!="read dir/sub: is a directory"||string(startup)!="B"{panic("snapshot")}
  data[0]++
  b[0]++
  return label+string(data)+string(b)
}`
	assets := fstest.MapFS{"dir/a": {Data: []byte("A")}, "dir/sub/b": {Data: []byte("B")}, "dir/empty": {}}
	p, err := CompileFilesWithEmbed(map[string]string{"assets.go": src}, nil, assets)
	if err != nil {
		t.Fatal(err)
	}
	clear(assets)
	for range 2 {
		wire, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		again, err := runtime.MarshalBytecode(p)
		if err != nil || !bytes.Equal(again, wire) {
			t.Fatal("unstable image", err)
		}
		p, err = runtime.LoadBytecode(wire)
		if err != nil {
			t.Fatal(err)
		}
		clear(wire)
		for range 2 {
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			f, err := i.Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"ABC", "ACC"} {
				if v, e := f.Call(); e != nil || v.Text() != want {
					t.Fatal(v, e, want)
				}
			}
		}
	}
}

func TestImageBadEmbedded(t *testing.T) {
	scalar := engine.ImageEmbed{Index: 0, Kind: engine.Text}
	tree := engine.ImageEmbed{Index: 1, Kind: engine.Structure, Files: []bytecode.Entry[string]{{Key: "a"}}}
	reject := func(rows ...engine.ImageEmbed) {
		t.Helper()
		img := image.Program{
			Target: "js/wasm", Globals: 3, Embedded: rows,
			Variables: []bytecode.Variable[engine.Kind]{{Name: "s", Index: 0, Kind: engine.Text}},
			Aggregates: []engine.ImageAggregate{
				{Index: 1, Kind: engine.Structure, Record: engine.ImageRecord{{Width: 1}}},
				{Index: 2, Kind: engine.ArrayOf(engine.Integer, 0)},
			},
		}
		raw, err := image.Encode(token.NewFileSet(), &img)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runtime.LoadBytecode(raw); err == nil {
			t.Fatal("accepted", rows)
		}
	}
	reject(scalar, scalar)
	reject(tree, scalar)
	reject(engine.ImageEmbed{Index: 2, Kind: engine.Text})
	reject(engine.ImageEmbed{Index: 3, Kind: engine.Text})
	reject(engine.ImageEmbed{Kind: engine.Integer})
	reject(engine.ImageEmbed{Kind: engine.ByteSlice})
	reject(engine.ImageEmbed{Kind: engine.Structure, Files: tree.Files})
	reject(engine.ImageEmbed{Kind: engine.Text, Files: tree.Files})
	reject(engine.ImageEmbed{Index: 1, Kind: engine.Structure, Data: "mixed", Files: tree.Files})
	reject(engine.ImageEmbed{Index: 1, Kind: engine.Structure})
	for _, paths := range [][]string{{"."}, {"../x"}, {"a", "a"}, {"b", "a"}, {"a", "a/b"}} {
		v := engine.ImageEmbed{Index: 1, Kind: engine.Structure}
		for _, name := range paths {
			v.Files = append(v.Files, bytecode.Entry[string]{Key: name})
		}
		reject(v)
	}
}

func TestImageArrayCastValidation(t *testing.T) {
	for _, c := range []engine.ArrayCast{
		{Kind: engine.Integers},
		{Kind: engine.ArrayOf(engine.Tuple, 2)},
		{Kind: engine.ArrayOf(engine.Integer, engine.MaxElements+1)},
		{Kind: engine.ArrayOf(engine.Integer, 2), Src: 4},
		{Kind: engine.ArrayOf(engine.ByteKind, 0), Dst: 4, Pointer: true},
	} {
		if _, err := (engine.ImageOperation{ArrayCast: &c}).Restore(4); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestImageAddressValidation(t *testing.T) {
	for _, c := range []engine.AddressPlan{
		{Op: 255, Element: 1},
		{Op: engine.EraseAddress},
		{Op: engine.EraseAddress, Element: 1, Src: 4},
		{Op: engine.EraseAddress, Element: 1, Array: &engine.ArraySpan{Element: 1, Length: -1, Width: 8}},
		{Op: engine.EraseAddress, Element: 1, Array: &engine.ArraySpan{Element: 1, Length: 2, Width: 3}},
		{Op: engine.ProjectAddress, Element: 1, Array: &engine.ArraySpan{}},
		{Op: engine.ProjectAddress, Element: 1, Dst: 4},
		{Op: engine.OffsetAddress, Offset: 4},
		{Op: engine.OffsetAddress, Element: 1},
		{Op: engine.AddressToken, Element: 1},
		{Op: engine.AddressToken, Array: &engine.ArraySpan{}},
		{Op: engine.AddressToken, Wide: true},
		{Op: engine.UnwrapAddress, Element: 1},
		{Op: engine.WrapAddress, Array: &engine.ArraySpan{}},
	} {
		if _, err := (engine.ImageOperation{Address: &c}).Restore(4); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
}

func TestImagePointerArgs(t *testing.T) {
	p, err := Compile("p.go", `package main
 type Hidden int
 type Address *int
 type Alias=int
 func set(x int, n *Alias, flag *bool){ *n+=x;*flag=true }
 func nilptr(p *int) bool {return p==nil}
 func hidden(p *Hidden) {}
 func named(p Address) {}
 func keep()func(*string){return func(p *string){*p="ok"}}
 func broad(p *any){*p=nil}
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wire, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		p, err = runtime.LoadBytecode(wire)
		if err != nil {
			t.Fatal(err)
		}
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		bind := func(name string) *engine.Func {
			t.Helper()
			f, e := i.Bind(name)
			if e != nil {
				t.Fatal(e)
			}
			return f
		}
		for _, name := range []string{"hidden", "named"} {
			if _, err = i.Bind(name); err == nil {
				t.Fatalf("exposed %s pointer", name)
			}
		}
		if got, e := bind("nilptr").Call(engine.Pointer[int](nil)); e != nil || !got.Bool() {
			t.Fatal(got, e)
		}
		var n int
		var ok bool
		f := bind("set")
		if _, e := f.Call(engine.Int(42), engine.Pointer(&n), engine.Pointer(&n)); e == nil || n != 0 {
			t.Fatal("accepted wrong pointer")
		}
		if _, e := f.Call(engine.Int(42), engine.Pointer(&n), engine.Pointer(&ok)); e != nil || !ok || n != 42 {
			t.Fatal(n, ok, e)
		}
		var v any = 42
		if _, e := bind("broad").Call(engine.AnyPointer(&v)); e != nil || v != nil {
			t.Fatal(v, e)
		}
		cb, e := bind("keep").Call()
		if e != nil {
			t.Fatal(e)
		}
		var s string
		if _, e := cb.Func().Call(engine.Pointer(&s)); e != nil || s != "ok" {
			t.Fatal(s, e)
		}
	}
}

func TestImagePointerRejectsBadKinds(t *testing.T) {
	p := new(engine.Program)
	f := &engine.Function{Module: p, FunctionCode: engine.FunctionCode{Params: []engine.Kind{engine.PointerKind, engine.Integer}}}
	for _, args := range [][]bytecode.PointerArg[engine.Kind]{
		{{Arg: 0, Elem: engine.Integer}}, {{Arg: 3, Elem: engine.Integer}}, {{Arg: 2, Elem: engine.Integer}}, {{Arg: 1, Elem: engine.Integer}, {Arg: 1, Elem: engine.Integer}},
		{{Arg: 1, Elem: engine.HostPointer}}, {{Arg: 1, Elem: engine.PointerKind}}, {{Arg: 1, Elem: engine.AnySlice}}, {{Arg: 1, Elem: engine.Void}},
	} {
		v := engine.FunctionImage{Pointers: args}
		if err := v.RestoreInputs(f); err == nil {
			t.Fatal("accepted", args)
		}
	}
	for _, elem := range []engine.Kind{engine.Structure, engine.EmptyRecord, engine.PointerKind, engine.AnySlice, ^engine.Kind(0)} {
		f.BindInput(0, engine.ParamBinding{Pointer: elem})
		if err := new(engine.FunctionImage).SaveInputs(f); err == nil {
			t.Fatal("saved invalid pointer element", elem)
		}
	}
}

func TestImageInvalidAssertions(t *testing.T) {
	for _, v := range []engine.ImageDynamic{
		{Kind: engine.PointerKind, Pointer: engine.AnySlice}, {Kind: engine.PointerKind, Pointer: engine.Text, Native: true},
		{Kind: engine.Integer, Pointer: engine.Integer}, {Kind: engine.InterfaceKind, Check: "missing"},
		{Kind: engine.Integer, Check: "Read"}, {Kind: engine.AnyKind, Native: true, Check: "error"},
	} {
		if _, err := v.Restore(new(engine.Program), nil); err == nil {
			t.Errorf("accepted %+v", v)
		}
	}
}

func TestRecordShapeImage(t *testing.T) {
	child := engine.Fields{{}, {X: engine.Fields{}}}
	original := &engine.RecordShape{Zero: engine.Fields{{}, {X: child}, {}, {X: child}}, Slots: 8}
	rows, err := original.SaveImage()
	if err != nil {
		t.Fatal(err)
	}
	want := engine.ImageRecord{
		{Width: 4}, {Index: 2, Width: 2}, {Index: 4, Width: 2}, {Index: 6}, {Index: 8},
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("breadth-first layout = %v, want %v", rows, want)
	}
	got, err := rows.Restore()
	if err != nil || !reflect.DeepEqual(got, original) {
		t.Fatal(got, err)
	}
	a, b := got.Zero[1].X.(engine.Fields), got.Zero[3].X.(engine.Fields)
	a[0].I = 2
	if b[0].I != 0 || child[0].I != 0 {
		t.Fatal("overlapping record fields")
	}
}

func TestInvalidRecordImage(t *testing.T) {
	for _, shape := range []*engine.RecordShape{
		nil,
		{Zero: engine.Fields{{I: 1}}, Slots: 1},
		{Zero: engine.Fields{vm.Number(math.Copysign(0, -1))}, Slots: 1},
		{Zero: engine.Fields{{X: []map[string]int{nil}}}, Slots: 2},
		{Zero: engine.Fields{{}}, Slots: 2},
	} {
		if rows, err := shape.SaveImage(); err == nil {
			t.Fatalf("saved invalid shape %+v", rows)
		}
	}
	var big engine.ImageRecord
	for j := 0; j < 18; j++ {
		big = append(big, bytecode.RecordEntry[engine.Kind]{Index: j, Width: math.MaxUint16 - 1})
	}
	for _, rows := range []engine.ImageRecord{
		nil, {{Index: 1, Width: 1}}, {{Index: 0, Width: -1}}, {{Index: 0, Width: math.MaxUint16}}, big,
		{{}, {Index: 1}}, {{Width: 1}, {Index: 1}, {Index: 1, Width: 1}}, {{Width: 1}, {Index: 2, Width: 1}},
		{{Width: 1, Array: engine.ArrayOf(engine.Integer, 1)}},
		{{Width: 1}, {Index: 1, Width: 1, Array: engine.ArrayOf(engine.Integer, 1)}},
		{{Width: 1}, {Index: 1, Width: 1, Array: engine.ArrayOf(engine.Structure, 0)}},
		{{Width: 1}, {Index: 1, Array: engine.ArrayOf(engine.ArrayKind, 1)}},
		{{Width: 1}, {Index: 1, Width: 1, Array: engine.ArrayOf(engine.ArrayKind, 1)}},
		{{Width: 1}, {Index: 1, Width: 1, Array: engine.ArrayOf(engine.ArrayKind, 1)}, {Index: 2, Width: 1}},
		{{Width: 1}, {Index: 1, Width: 1, Array: engine.ArrayOf(engine.Structure, 1024)}, {Index: 2, Array: engine.ArrayOf(engine.Integer, 1024)}},
	} {
		if _, err := rows.Restore(); err == nil {
			t.Fatal("restored invalid record", rows)
		}
	}
}

func TestRecordImageRoundTrip(t *testing.T) {
	const src = `package main
 type Inner struct{ N int; Tag struct{} }
 type Row struct{ Head struct{}; Left,Right Inner; Next *Row }
 func Run()int{
  var x Row
  x.Left.N=40
  y:=x
  y.Left.N+=2
  if x.Left.N!=40||y.Right.N!=0||y.Next!=nil{return -1}
  return y.Left.N
 }`
	p, err := Compile("record.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wire, err := runtime.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		p, err = runtime.LoadBytecode(wire)
		if err != nil {
			t.Fatal(err)
		}
		clear(wire)
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		fn, err := i.Bind("Run")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			got, err := fn.Call()
			if err != nil || got.Int() != 42 {
				t.Fatal(got, err)
			}
		}
	}
}

func TestImageRecordArrayLayout(t *testing.T) {
	child := &engine.RecordShape{Zero: engine.Fields{{X: []int{0}}}, Slots: 2}
	root := &engine.RecordShape{Zero: engine.Fields{{X: child.Template(engine.ArrayOf(engine.Structure, 1000))}, {X: []byte{}}}, Slots: 3002}
	rows, e := root.SaveImage()
	if e != nil || len(rows) != 4 {
		t.Fatal(rows, e)
	}
	got, e := rows.Restore()
	if e != nil || !reflect.DeepEqual(got, root) {
		t.Fatal(e)
	}
}

func TestImageRejectsWrongRecordZero(t *testing.T) {
	shape := engine.ImageRecord{{Width: 1}}
	array := engine.ArrayOf(engine.Structure, 42)
	for _, v := range []engine.ImageOperation{
		{Zero: &engine.RecordZero{Kind: array}},
		{Zero: &engine.RecordZero{Kind: engine.ArrayOf(engine.ArrayKind, 1)}, Shape: &shape},
		{Zero: &engine.RecordZero{Kind: engine.ArrayOf(engine.Integer, 1), Missing: true}, Shape: &shape},
		{Sequence: &engine.SequenceCall{Kind: engine.ArraySlice, Op: "clear"}, Shape: &shape},
		{Zero: &engine.RecordZero{Kind: array, Dst: 2}, Shape: &shape},
		{Zero: &engine.RecordZero{Kind: engine.ArrayOf(engine.Integer, 2)}, Shape: &shape},
		{Zero: &engine.RecordZero{Kind: engine.ArrayOf(engine.Structure, engine.MaxSlots)}, Shape: &shape},
		{Sequence: &engine.SequenceCall{Kind: engine.Integers, Op: "clear"}, Shape: &shape},
		{Zero: &engine.RecordZero{Kind: array}, Shape: &shape, Bounds: &engine.BoundsCheck{Op: engine.CheckIndex}},
	} {
		if _, err := v.Restore(2); err == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
}

func TestImageInvalidDynamicKeys(t *testing.T) {
	nested := engine.ImageRecord{{Width: 1}, {Index: 1, Width: 1}}
	for _, v := range []engine.ImageDynamic{
		{Kind: engine.Structure},
		{Kind: engine.Integer, Shape: nested},
		{Kind: engine.Structure, Shape: nested, Comparable: true},
		{Kind: engine.Structure, Shape: nested, Comparable: true, Fields: []engine.KeyField{{Kind: engine.Structure}}},
		{Kind: engine.Structure, Shape: nested, Comparable: true, Fields: []engine.KeyField{{Kind: engine.Integer}}},
		{Kind: engine.Structure, Shape: nested, Comparable: true, Fields: []engine.KeyField{{Kind: engine.Structure, Fields: []engine.KeyField{{Kind: engine.Integers}}}}},
		{Kind: engine.Integers, Comparable: true},
		{Kind: engine.Integer, Fields: []engine.KeyField{{Kind: engine.Integer}}},
		{Kind: engine.ArrayOf(engine.Structure, engine.MaxSlots), Shape: nested},
		{Kind: engine.ArrayOf(engine.Callable, 2), Comparable: true},
	} {
		if _, err := v.Restore(new(engine.Program), nil); err == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
}

func TestImageRejectsInvalidComparison(t *testing.T) {
	for _, c := range []engine.EqualPlan{
		{Kind: engine.Structure, Left: 2}, {Kind: engine.Structure, Right: 2}, {Kind: engine.Structure, Dst: 2},
		{Kind: engine.Integer}, {Kind: engine.ArrayOf(engine.Callable, 2)},
		{Kind: engine.Structure, Fields: []engine.KeyField{{Kind: engine.Integers}}},
		{Kind: engine.ArrayOf(engine.PointerKind, 1), Fields: []engine.KeyField{{Kind: engine.Text}}},
		{Kind: engine.ArrayOf(engine.ArrayKind, 1)},
		{Kind: engine.ArrayOf(engine.ArrayKind, 1), Fields: []engine.KeyField{{Kind: engine.Integer}}},
	} {
		if _, err := (engine.ImageOperation{Equal: &c}).Restore(2); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
