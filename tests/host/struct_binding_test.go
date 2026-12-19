package host_test

import (
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestStructBinding(t *testing.T) {
	const src = `package unicode
 type Range16 struct{Lo,Hi,Stride uint16}
 var Saved any
 var origin=Range16{1,2,3}
 func Box()any{return origin}
 func Read(x any)uint16{v,ok:=x.(Range16);if !ok{return 0};v.Lo++;return v.Lo}
 func Get()uint16{return Saved.(Range16).Lo}
 func Expand(x ...any)uint16{return Read(x[0])}
 func Change(){origin.Lo=21}
 func Produce()Range16{return origin}
 func Store(x Range16){origin=x}
 func Export() func() Range16{return Produce}
 `
	typ := reflect.TypeFor[unicode.Range16]()
	opt := compiler.Options{ExposeMethods: true, StructType: func(pkg, name string, base reflect.Type) reflect.Type {
		if pkg != "unicode" || name != "Range16" || !typ.AssignableTo(base) {
			t.Fatal(pkg, name, base)
		}
		return typ
	}}
	p, err := opt.CompileFiles(map[string]string{"r.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkStructBinding(t, p)
	for range 2 {
		wire := ixgotest.Marshal(t, p)
		if q, e := x.LoadBytecode(wire); e == nil || q != nil {
			t.Fatal("missing record resolver")
		}
		p, err = opt.LoadBytecode(wire, nil)
		if err != nil {
			t.Fatal(err)
		}
		clear(wire)
		checkStructBinding(t, p)
	}
}
func checkStructBinding(t *testing.T, p *x.Program) {
	t.Helper()
	i := ixgotest.New(t, p)
	boxed := ixgotest.Invoke(t, i, "Box")
	want := unicode.Range16{Lo: 1, Hi: 2, Stride: 3}
	ixgotest.Invoke(t, i, "Change")
	if boxed.Interface() != want || boxed.Type() != "any" {
		t.Fatal(boxed.Interface())
	}
	r, err := i.Named("Range16", x.Record(x.Uint16(1), x.Uint16(2), x.Uint16(3)))
	if err != nil || r.Interface() != want {
		t.Fatal(r, err)
	}
	for _, v := range []x.Value{r, boxed, x.Any(want)} {
		if ixgotest.Invoke(t, i, "Read", v).Uint16() != 2 {
			t.Fatal("read")
		}
		if err := i.SetGlobal("Saved", v); err != nil {
			t.Fatal(err)
		}
		if ixgotest.Invoke(t, i, "Get").Uint16() != 1 {
			t.Fatal("global")
		}
		if ixgotest.Invoke(t, i, "Expand", v).Uint16() != 2 {
			t.Fatal("variadic")
		}
		if v.Interface() != want {
			t.Fatal("mutated")
		}
	}
	if ixgotest.Invoke(t, i, "Read", x.Any(unicode.Range32{Lo: 1})).Uint16() != 0 {
		t.Fatal("foreign type")
	}
	j := ixgotest.New(t, p)
	if ixgotest.Invoke(t, j, "Read", boxed).Uint16() != 0 {
		t.Fatal("foreign script box")
	}
	for _, name := range []string{"Store", "Produce"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatal("direct struct", name)
		}
	}
	if _, err := ixgotest.Bind(t, i, "Export").Call(); err == nil {
		t.Fatal("closure")
	}
	if _, err := i.Named("Range16", x.Record(x.Int(3))); err == nil {
		t.Fatal("bad layout")
	}
}

func TestStructBindingInvalid(t *testing.T) {
	opt := compiler.Options{StructType: func(string, string, reflect.Type) reflect.Type { return reflect.TypeFor[unicode.Range16]() }}
	for _, src := range []string{"struct{Lo uint16}", "struct{Lo,Hi,Stride uint32}", "struct{Lo,Hi,Stride uint16 `json:\"tag\"`}", "struct{Hi,Lo,Stride uint16}"} {
		if _, err := opt.CompileFiles(map[string]string{"r.go": "package unicode;type Range16 " + src + ";func Box()any{return Range16{}}"}, nil); err == nil {
			t.Fatal(src)
		}
	}
}

func TestStructBindingHidden(t *testing.T) {
	for _, src := range []string{
		"struct{n int}", "struct{X *int}", "struct{X []int}", "struct{N int};func (*T) Set(){}",
		"struct{N int};func (T) hidden(){}", "struct{N int};func (*T) hidden(){}",
		"struct{N Code};type Code uint16", "struct{N Alias};type Alias = Code;type Code uint16",
	} {
		checkScriptStruct(t, "package main;type T "+src+";func Box()any{return T{}}", "Box")
	}
}

func TestStructBindingResolver(t *testing.T) {
	files := map[string]string{"input.go": "package unicode;type Range16 struct{Lo,Hi,Stride uint16};func Box()any{return Range16{}}"}
	opt := compiler.Options{StructType: func(string, string, reflect.Type) reflect.Type { panic("bad layout") }}
	if _, err := opt.CompileFiles(files, nil); err == nil || !strings.Contains(err.Error(), "bad layout") {
		t.Fatal(err)
	}
	opt.StructType = func(string, string, reflect.Type) reflect.Type { return nil }
	for _, opt := range []compiler.Options{opt, {}} {
		checkUnboundStructs(t, opt, files, "Box")
	}
}

// Declared names may be private. Only the public fields cross the boundary.
type hiddenBindingRecord struct{ N uint16 }

func TestStructBindingPrivateNameAndAliases(t *testing.T) {
	const library = `package records
 type Word = uint16
 type hiddenBindingRecord struct { N Word }
 type Public = hiddenBindingRecord
 func New() any { return Public{N:42} }
 func Read(v any) uint16 { return v.(Public).N }
 `
	typ := reflect.TypeFor[hiddenBindingRecord]()
	src := `package main
 import records "` + typ.PkgPath() + `"
 func Run() any { return records.New() }
 func Read(v any) uint16 { return records.Read(v) }`
	calls := 0
	opt := compiler.Options{ExposeMethods: true, StructType: func(pkg, name string, base reflect.Type) reflect.Type {
		calls++
		if pkg != typ.PkgPath() || name != typ.Name() || base.Field(0).Type != reflect.TypeFor[uint16]() {
			t.Fatal(pkg, name, base)
		}
		return typ
	}}
	p, err := opt.CompileFiles(map[string]string{"run.go": src}, x.Bindings{typ.PkgPath(): x.SourcePackage{"lib.go": library}})
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	v := ixgotest.Invoke(t, i, "Run").Interface()
	if calls != 1 || v != (hiddenBindingRecord{42}) || ixgotest.Invoke(t, i, "Read", x.Any(v)).Uint16() != 42 {
		t.Fatal(calls, v)
	}
}

func TestStructBindingGenericInstantiations(t *testing.T) {
	const src = `package main
 type Box[T any] struct {N T}
 type Number = Box[int]
 type Text = Box[string]
 func Make[T any](x T) any {return Box[T]{x}}
 func Int()any{return Number{42}}
 func String()any{return Text{"hello"}}
 func Check()bool{
 return Make(42)==Int()&&Make("hello")==String()&&Int().(Number).N==42&&String().(Text).N=="hello"
 }
 `
	i := checkScriptStruct(t, src, "Int", "String")
	if !ixgotest.Invoke(t, i, "Check").Bool() {
		t.Fatal("mixed instantiations")
	}
}

func checkScriptStruct(t *testing.T, src string, names ...string) *x.Instance {
	t.Helper()
	opt := compiler.Options{ExposeMethods: true, StructType: func(pkg, name string, base reflect.Type) reflect.Type {
		t.Fatal("unexpected binding", pkg, name, base)
		return nil
	}}
	return checkUnboundStructs(t, opt, map[string]string{"r.go": src}, names...)
}

func checkUnboundStructs(t *testing.T, opt compiler.Options, files map[string]string, names ...string) *x.Instance {
	t.Helper()
	p, err := opt.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	for _, fn := range names {
		if _, err := ixgotest.Bind(t, i, fn).Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
			t.Fatal(fn, err)
		}
	}
	return i
}
