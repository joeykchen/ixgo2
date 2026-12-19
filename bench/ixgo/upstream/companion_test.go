package upstream

import (
	"go/ast"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// A companion runs package-private calls from a separate file on both
// interpreters. Preserve the package path: it qualifies unexported methods.
type companion struct{ path, src string }

const foldInt = "TestSCCPGoGolden/fold-int"

func unexpectedExternal() { panic("unexpected external") }

// Provide exactly one ready send case. All four paths must receive
// the full sequence, and each deferred close must run on every call.
func selectInputs() [][]ixgo2.Value {
	rows := make([][]ixgo2.Value, 4)
	for i := range rows {
		args := []ixgo2.Value{ixgo2.Int(3)}
		for j := range rows {
			capacity := 0
			if i == j {
				capacity = 3
			}
			args = append(args, ixgo2.Chan(make(chan int, capacity)))
		}
		rows[i] = args
	}
	return rows
}

// Probe declarations from the wire tests in their original package. The
// metadata tests independently exercise the uninstantiated type graph.
func wireProbe(src string) companion {
	return companion{"test/wire", "package wire\n" + src}
}

func readValue(path, pkg string) companion {
	return companion{path, "package " + pkg + "\nfunc Read() int { return Value }"}
}

const linkValue = `package pkg
func Probe() (int, int) { before := v; v++; return before, v }`

var companions = map[packageKey]companion{
	{"TestLinknameError3", "pkg"}:                   {"pkg", linkValue},
	{"TestInstructionExclusiveLinknameInit", "pkg"}: {"pkg", linkValue},

	{"TestDescriptionRegisterLookup", "main"}: {"main", `package main
func Probe(n int) int { Global = n; return Global + 3 }`},
	{"TestBytecodeGetConstFloatKind", "main"}: {"main", `package main
func Constants() (int, float64, float64, float64) { return Integer, Float, Typed, Fraction }`},
	{"TestCompilerGetSymbolAmbiguousPackage", "main"}: {"main", `package main
import one "example.com/one"
import two "example.com/two"
func Qualified() (int, int) { return one.Value, two.Value }`},
	{"TestCompilerGetSymbolAmbiguousPackage", "shared"}: readValue("example.com/one", "shared"),
	{"TestReplImportRunsPackageInit", "replinit"}:       readValue("test/replinit", "replinit"),
	{"TestReplInspectGenericType", "boxes"}: {"example.com/boxes", `package boxes
type IntBox = Box[int]
func Probe() int { return IntBox{Value: 42}.Value }`},

	{"TestBytecodeTypesUnsupported", "wire"}: wireProbe(`
func constrained[T C](v T) T { return F(Box[T]{V: v}.V) }
func Probe(n int) int { return constrained(n) }`),
	{"TestBytecodeTypesRoundTrip", "wire"}: wireProbe(`
func Probe() (bool, bool, bool, int, string) {
 var n Alias
 n.Next = &n
 var p I = Other{&n}
 var l Left
 l.Right = &Right{Left: &l}
 B.Value, S.Value = 42, "text"
 return p.Push(1, "rest") == n.Next, l.Right.Left == &l, F == nil, B.Get(), S.Get()
}`),
	{"TestTypeGraphIdentity", "wire"}: wireProbe(`
func Probe() (bool, bool, int, string) {
 var n Node
 n.Next = &n
 B.V, S.V = 42, "text"
 _, same := any(B).(Box[string])
 return n.Next.Next == &n, same, B.V, S.V
}`),
	{"TestBytecodeGenericInstanceIdentity", "wire"}: wireProbe(`
func Probe() (bool, bool, string) {
 a := Box[string]{Value: "text"}
 a.Next = &a
 b, same := any(a).(Box[string])
 _, cross := any(a).(Box[int])
 return same, cross, b.Next.Value
}`),
	{"TestBytecodeLocalGenericInstance", "wire"}: wireProbe(`
func Probe() (int, bool) {
 type L int
 b := Box[map[string][]L]{v: map[string][]L{"k": {42}}}
 {
  type L int
  _, same := any(b).(Box[map[string][]L])
  return int(b.v["k"][0]), same
 }
}`),
	{"TestTypeHasLocalScope", "wire"}: wireProbe(`
type Global int
func Probe() (bool, bool) {
 type Local int
 l, g := Box[Box[Local]]{}, Box[Box[Global]]{}
 {
  type Local int
  _, sameLocal := any(l).(Box[Box[Local]])
  _, sameGlobal := any(g).(Box[Box[Global]])
  return sameLocal, sameGlobal
 }
}`),

	{foldInt, "test"}: {"test", `package test
func Results(b bool)(int8,uint8,uint32,uint64,uintptr,bool,int){
 signed(b); unsigned(b); widths(b); booleans(b)
 return int8Sink,uint8Sink,uint32Sink,uint64Sink,uintptrSink,boolSink,capture(4)()
}`},
	{"TestSCCPGoGolden/fold-float", "test"}: {"test", `package test
func Results(b bool)(float32,float64,bool,float64){
 fold32(b);fold64(b); n:=float64Sink;exceptional(b)
 return float32Sink,n,boolSink,float64Sink
}`},
	{"TestSCCPGoGolden/fold-convert", "test"}: {"test", `package test
func Results(b bool)(int8,int16,int32,uint8,float32,float64,string){
 conversions(b)
 return int8Sink,int16Sink,int32Sink,uint8Sink,float32Sink,float64Sink,stringSink
}`},
	{"TestRewrite", "p"}: {"p", `package p
func Probe() (uintptr, uintptr, uintptr, uintptr) {
 return size, layout(byte(0)), layout(int64(0)), layout([3]uint16{})
}`},
	{"TestGenericUnsafeImportedSource", "layout"}: {"layout", `package layout
func Probe() (uintptr,uintptr,uintptr,uintptr,uintptr,uintptr,uintptr,uintptr) {
 a,b,c:=Box[int16]{}.Layout()
 d,e,f:=Box[any]{}.Layout()
 return a,b,c,Offset[int16](),d,e,f,Offset[any]()
}`},
	{distinctTest, "a"}: {"test/a", `package a
func InvokeA(){var i I=T{}; i.m()}`},
	{distinctTest, "b"}: {"test/b", `package b
import "test/a"
func InvokeB() bool {
 v,ok:=any(T{}).(interface{m(); a.I})
 if ok {F1(v); F2(v)}
 return ok
}`},
}

func (c companion) entries(src string) []probe {
	out := entries(src)
	if c.src != "" {
		for _, p := range entries(c.src) {
			p.variant += "[host]"
			if len(p.params) == 0 {
				p.bound = [][]ixgo2.Value{nil}
			}
			out = append(out, p)
		}
	}
	return out
}

func (c companion) files(src string) map[string]string {
	files := map[string]string{"main.go": src}
	if c.src != "" {
		files["probe.go"] = c.src
	}
	return files
}

func (c companion) loadReference(ctx *ixgo.Context, src string) (*ixgo.Interp, error) {
	if c.src == "" {
		return ctx.LoadInterp("main.go", src)
	}
	return loadReferenceFiles(ctx, c.path, c.files(src))
}

func loadReferenceFiles(ctx *ixgo.Context, path string, files map[string]string) (*ixgo.Interp, error) {
	tree := &ast.Package{Files: map[string]*ast.File{}}
	for name, src := range files {
		f, err := ctx.ParseFile(name, src)
		if err != nil {
			return nil, err
		}
		tree.Name = f.Name.Name
		tree.Files[name] = f
	}
	pkg, err := ctx.LoadAstPackage(path, tree)
	if err != nil {
		return nil, err
	}
	return ctx.NewInterp(pkg)
}
