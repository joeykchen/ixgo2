package compiler

import (
	"encoding"
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"math"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
	_ "github.com/joeykchen/ixgo2/runtime/exactconst"
	_ "github.com/joeykchen/ixgo2/runtime/scriptreflect"
)

func (c *compiler) bindLibrary(pkg *types.Package) error {
	for name, a := range engine.LibraryAdapters(pkg.Path()) {
		obj, ok := libraryObject(pkg, name).(*types.Var)
		if !ok {
			return fmt.Errorf("ixgo2: missing library adapter %s.%s", pkg.Path(), name)
		}
		sig, ok := obj.Type().(*types.Signature)
		if !ok || sig.Variadic() || sig.Params().Len() != a.In || sig.Results().Len() != a.Out {
			return fmt.Errorf("ixgo2: incompatible library adapter %s.%s", pkg.Path(), name)
		}
		o := engine.HostOrigin{Name: pkg.Path() + "." + name, Signature: a.Signature, Private: true}
		c.hosts[obj] = declaredHost{Host: engine.Host{Call: a.Invoke, Origin: o}, signature: sig}
	}
	c.bindLibraryControls(pkg)
	return nil
}

func (c *compiler) bindLibraryControls(pkg *types.Package) {
	if pkg.Path() == "fmt" {
		c.formatPackage = pkg
	}
	for name, op := range libraryControls[pkg.Path()] {
		c.hosts[libraryObject(pkg, name)] = declaredHost{control: op}
	}
}

func libraryObject(pkg *types.Package, name string) types.Object {
	return pkg.Scope().Lookup(name)
}

// Control operations compile to VM instructions, never native process or goroutine exits.
type controlOp engine.Opcode

// Library controls are private declarations with the same host replacement
// shape. Keeping the package/name table together avoids a switch whose cases
// only differ in the opcode they install.
var libraryControls = map[string]map[string]engine.Opcode{
	"runtime": {
		"registerFinalizer": engine.OpSetFinalizer,
		"capture":           engine.OpCapturePCs,
		"stack":             engine.OpStack,
		"lookup":            engine.OpLookupPC,
	},
	"sync": {"acquire": engine.OpAcquire},
	"os":   {"acquire": engine.OpAcquire},
	"iter": {"switchStack": engine.OpSwitchStack},
}

type libraryDecimal string

type libraryInteger struct {
	typ types.Type
	n   int64
}

// Both Kind enumerations use contiguous values starting at zero. Keep
// their declared types so comparisons across the two packages still fail.
func (lib standardLibrary) bindEnum(typ types.Type, names string) {
	prefix := typ.(*types.Named).Obj().Pkg().Path() + "."
	for i, name := range strings.Fields(names) {
		lib.add(prefix+name, libraryInteger{typ, int64(i)})
	}
}

func matchStreamMethod(m *types.Func) *engine.StreamMethod {
	s := streamMethods[m.Name()]
	if s == nil || !types.Identical(streamSignature(s).Type(), m.Type()) {
		return nil
	}
	return s
}

func streamInterface(t *types.Interface) *engine.StreamMethod {
	if t.NumMethods() != 1 {
		return nil
	}
	return matchStreamMethod(t.Method(0))
}

var (
	reflectAPI = struct {
		value           *types.Named
		call, callSlice *types.Func
		selects         map[*types.Signature]bool
	}{selects: make(map[*types.Signature]bool)}
	reflectedType, constantType *types.Named
	streamMethods               = make(map[string]*engine.StreamMethod)
	queryMethods                = make(map[*types.Func]engine.NativeQuery)
	queryInterfaces             = make(map[string][]*libraryFunction)
)

func streamSignature(s *engine.StreamMethod) *types.Func {
	return standard["io"][s.GoType.String()].(libraryType).typ.Underlying().(*types.Interface).Method(0)
}

func nativeQuery(m *types.Func) engine.NativeQuery {
	if s := matchStreamMethod(m); s != nil {
		return s.Run
	}
	for _, q := range queryInterfaces[m.Name()] {
		if types.Identical(m.Type(), q.sig) {
			return q.run
		}
	}
	return engine.NativeQuery{}
}

// The compiler indexes symbols by package for import resolution. Type
// declarations, typed constants and query signatures stay out of the linker.
type standardLibrary map[string]runtime.Bindings

func (lib standardLibrary) add(name string, value any) {
	pkg := name[:strings.LastIndexByte(name, '.')]
	if lib[pkg] == nil {
		lib[pkg] = runtime.Bindings{}
	}
	lib[pkg][name] = value
}

var standard = newStandardLibrary()

func newStandardLibrary() standardLibrary {
	lib := standardLibrary{
		"math": {
			// The script target has a 64-bit word, even when compiled by a 32-bit host.
			"math.MinInt": int64(math.MinInt64), "math.MaxInt": int64(math.MaxInt64), "math.MaxUint": uint64(math.MaxUint64),
			"math.MinInt8": math.MinInt8, "math.MaxInt8": math.MaxInt8, "math.MaxUint8": math.MaxUint8,
			"math.MinInt16": math.MinInt16, "math.MaxInt16": math.MaxInt16, "math.MaxUint16": math.MaxUint16,
			"math.MinInt32": math.MinInt32, "math.MaxInt32": math.MaxInt32, "math.MaxUint32": uint64(math.MaxUint32),
			"math.MinInt64": int64(math.MinInt64), "math.MaxInt64": int64(math.MaxInt64), "math.MaxUint64": uint64(math.MaxUint64),

			"math.Pi":                     libraryDecimal("3.14159265358979323846264338327950288419716939937510582097494459"),
			"math.E":                      libraryDecimal("2.71828182845904523536028747135266249775724709369995957496696763"),
			"math.MaxFloat64":             math.MaxFloat64,
			"math.SmallestNonzeroFloat64": math.SmallestNonzeroFloat64,
		},
		"os": {"os.Exit": controlOp(engine.OpExit)},
		"runtime": {
			"runtime.Compiler":     goruntime.Compiler,
			"runtime.GOOS":         goruntime.GOOS,
			"runtime.GOARCH":       goruntime.GOARCH,
			"runtime.Goexit":       controlOp(engine.OpGoexit),
			"runtime.Breakpoint":   controlOp(engine.OpYield),
			"runtime.Gosched":      controlOp(engine.OpGosched),
			"runtime.NumGoroutine": controlOp(engine.OpNumGoroutine),
		},
	}
	for name, value := range engine.StandardBindings() {
		lib.add(name, value)
	}
	m := newImportedNames()
	lib.add("go/token.FileSet", declaredType[token.FileSet]())
	lib.add("fmt.Stringer", declaredType[fmt.Stringer]())
	lib.add("encoding.BinaryMarshaler", declaredType[encoding.BinaryMarshaler]())
	lib.add("encoding.BinaryUnmarshaler", declaredType[encoding.BinaryUnmarshaler]())
	lib.add("encoding.BinaryAppender", declaredType[encoding.BinaryAppender]())
	lib.add("encoding.TextMarshaler", declaredType[encoding.TextMarshaler]())
	lib.add("encoding.TextUnmarshaler", declaredType[encoding.TextUnmarshaler]())
	lib.add("encoding.TextAppender", declaredType[encoding.TextAppender]())
	lib.add("path/filepath.WalkFunc", libraryType{m.lookup(reflect.TypeFor[filepath.WalkFunc]())})
	for _, t := range []reflect.Type{reflect.TypeFor[fs.FileInfo](), reflect.TypeFor[fs.FileMode]()} {
		typ := libraryType{m.lookup(t)}
		lib.add("io/fs."+t.Name(), typ)
		lib.add("os."+t.Name(), typ)
	}
	for name, s := range engine.StreamMethods() {
		streamMethods[name] = &s
		lib.add(s.GoType.String(), libraryType{m.lookup(s.GoType)})
	}
	m.declareReflection(lib)
	m.declareQueries(lib)
	for t, n := range m.named {
		switch t.PkgPath() {
		case "reflect", "go/constant", "runtime":
			lib.add(t.PkgPath()+"."+t.Name(), libraryType{n})
		}
	}
	m.complete()
	return lib
}

// The interpreter implements only the explicitly registered operations.
// Do not import the host's private fields or the rest of its method sets.
func (m importedNames) declareReflection(lib standardLibrary) {
	reflectedType = m.declare(reflect.TypeFor[reflect.Type]())
	constantType = m.declare(reflect.TypeFor[constant.Value]())
	opaque := func(t reflect.Type, name string) *types.Named {
		n := m.declare(t)
		n.SetUnderlying(types.NewStruct([]*types.Var{types.NewField(0, n.Obj().Pkg(), name, types.Universe.Lookup("any").Type(), false)}, nil))
		return n
	}
	reflectAPI.value = opaque(reflect.TypeFor[reflect.Value](), "data")
	opaque(reflect.TypeFor[reflect.MapIter](), "iter")
	lib.bindEnum(m.lookup(reflect.TypeFor[reflect.Kind]()), `Invalid Bool
Int Int8 Int16 Int32 Int64 Uint Uint8 Uint16 Uint32 Uint64 Uintptr
Float32 Float64 Complex64 Complex128 Array Chan Func Interface Map
Pointer Slice String Struct UnsafePointer`)
	lib.add("reflect.Ptr", lib["reflect"]["reflect.Pointer"])
	dir := m.lookup(reflect.TypeFor[reflect.SelectDir]())
	lib.add("reflect.SelectSend", libraryInteger{dir, int64(reflect.SelectSend)})
	lib.add("reflect.SelectRecv", libraryInteger{dir, int64(reflect.SelectRecv)})
	lib.add("reflect.SelectDefault", libraryInteger{dir, int64(reflect.SelectDefault)})

	lib.bindEnum(m.lookup(reflect.TypeFor[constant.Kind]()), "Unknown Bool String Int Float Complex")
	reflectAPI.call = m.method("Call", reflect.Value.Call)
	reflectAPI.callSlice = m.method("CallSlice", reflect.Value.CallSlice)
	reflectAPI.value.AddMethod(reflectAPI.call)
	reflectAPI.value.AddMethod(reflectAPI.callSlice)
}

func (m importedNames) declareQueries(lib standardLibrary) {
	ifaces := map[*types.Named][]*types.Func{
		reflectedType: nil, constantType: {m.method("String", constant.Value.String)},
	}
	for key, q := range engine.NativeQueries() {
		if q.Form == engine.StreamQuery {
			continue
		}
		var recv *types.Var
		if q.Form == engine.MethodQuery {
			recv = types.NewVar(0, nil, "", m.lookup(q.Sig.In(0)))
		}
		sig := m.signature(q.Sig, recv)
		fn := &libraryFunction{sig, q.Run}
		if q.Selects {
			reflectAPI.selects[sig] = true
		}
		if recv == nil {
			lib.add(key, fn)
			continue
		}
		base := recv.Type()
		if ptr, ok := base.(*types.Pointer); ok {
			base = ptr.Elem()
		}
		owner := base.(*types.Named)
		name := key[strings.LastIndexByte(key, '.')+1:]
		method := types.NewFunc(0, owner.Obj().Pkg(), name, sig)
		if q.Sig.In(0).Kind() == reflect.Interface {
			queryInterfaces[name] = append(queryInterfaces[name], fn)
			if _, ok := ifaces[owner]; ok {
				ifaces[owner] = append(ifaces[owner], method)
			}
		} else {
			owner.AddMethod(method)
			queryMethods[method] = q.Run
		}
	}
	for typ, methods := range ifaces {
		pkg := typ.Obj().Pkg()
		methods = append(methods, types.NewFunc(0, pkg, "sealed", types.NewSignatureType(nil, nil, nil, nil, nil, false)))
		typ.SetUnderlying(types.NewInterfaceType(methods, nil).Complete())
	}
}
