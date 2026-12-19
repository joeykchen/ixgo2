package compiler

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/runtime"
)

func (c *compiler) bindLibrary(pkg *types.Package, adapters map[string]libcall.Adapter) error {
	for name, a := range adapters {
		obj, ok := pkg.Scope().Lookup(name).(*types.Var)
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
	return nil
}

type libraryInteger struct {
	typ types.Type
	n   int64
}

// Both Kind enumerations use contiguous values starting at zero. Keep
// their declared types so comparisons across the two packages still fail.
func bindEnum(out runtime.Bindings, typ types.Type, names string) {
	prefix := typ.(*types.Named).Obj().Pkg().Path() + "."
	for i, name := range strings.Fields(names) {
		out[prefix+name] = libraryInteger{typ, int64(i)}
	}
}

func matchStreamMethod(m *types.Func) *engine.StreamMethod {
	s := engine.StreamMethods[m.Name()]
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
	queryMethods                = make(map[*types.Func]*engine.NativeQueryFunc)
	queryInterfaces             = make(map[string][]*libraryFunction)
)

func streamSignature(s *engine.StreamMethod) *types.Func {
	return engine.Standard["io"][s.GoType.String()].(libraryType).typ.Underlying().(*types.Interface).Method(0)
}

func nativeQuery(m *types.Func) *engine.NativeQueryFunc {
	for _, q := range queryInterfaces[m.Name()] {
		if types.Identical(m.Type(), q.sig) {
			return q.run
		}
	}
	return nil
}

// Only the compiler needs go/types descriptions of the native operations.
func init() {
	m := newImportedNames()
	engine.Standard["go/token"] = runtime.Bindings{"go/token.FileSet": declaredType[token.FileSet]()}
	engine.Standard["go/constant"] = runtime.Bindings{}
	engine.Standard["fmt"]["fmt.Stringer"] = declaredType[fmt.Stringer]()
	engine.Standard["path/filepath"]["path/filepath.WalkFunc"] = libraryType{m.lookup(reflect.TypeFor[filepath.WalkFunc]())}
	engine.Standard["io/fs"] = runtime.Bindings{}
	for _, t := range []reflect.Type{reflect.TypeFor[fs.FileInfo](), reflect.TypeFor[fs.FileMode]()} {
		lib := libraryType{m.lookup(t)}
		engine.Standard["io/fs"]["io/fs."+t.Name()] = lib
		engine.Standard["os"]["os."+t.Name()] = lib
	}
	for _, s := range engine.StreamMethods {
		engine.Standard["io"][s.GoType.String()] = libraryType{m.lookup(s.GoType)}
	}
	m.declareReflection()
	m.declareQueries()
	for t, n := range m.named {
		switch t.PkgPath() {
		case "reflect", "go/constant", "runtime":
			engine.Standard[t.PkgPath()][t.PkgPath()+"."+t.Name()] = libraryType{n}
		}
	}
	m.complete()
}

// The interpreter implements only the explicitly registered operations.
// Do not import the host's private fields or the rest of its method sets.
func (m importedNames) declareReflection() {
	reflectedType = m.declare(reflect.TypeFor[reflect.Type]())
	constantType = m.declare(reflect.TypeFor[constant.Value]())
	opaque := func(t reflect.Type, name string) *types.Named {
		n := m.declare(t)
		n.SetUnderlying(types.NewStruct([]*types.Var{types.NewField(0, n.Obj().Pkg(), name, types.Universe.Lookup("any").Type(), false)}, nil))
		return n
	}
	reflectAPI.value = opaque(reflect.TypeFor[reflect.Value](), "data")
	opaque(reflect.TypeFor[reflect.MapIter](), "iter")
	bindEnum(engine.Standard["reflect"], m.lookup(reflect.TypeFor[reflect.Kind]()), `Invalid Bool
Int Int8 Int16 Int32 Int64 Uint Uint8 Uint16 Uint32 Uint64 Uintptr
Float32 Float64 Complex64 Complex128 Array Chan Func Interface Map
Pointer Slice String Struct UnsafePointer`)
	engine.Standard["reflect"]["reflect.Ptr"] = engine.Standard["reflect"]["reflect.Pointer"]
	dir := m.lookup(reflect.TypeFor[reflect.SelectDir]())
	engine.Standard["reflect"]["reflect.SelectSend"] = libraryInteger{dir, int64(reflect.SelectSend)}
	engine.Standard["reflect"]["reflect.SelectRecv"] = libraryInteger{dir, int64(reflect.SelectRecv)}
	engine.Standard["reflect"]["reflect.SelectDefault"] = libraryInteger{dir, int64(reflect.SelectDefault)}

	bindEnum(engine.Standard["go/constant"], m.lookup(reflect.TypeFor[constant.Kind]()), "Unknown Bool String Int Float Complex")
	reflectAPI.call = m.method("Call", reflect.Value.Call)
	reflectAPI.callSlice = m.method("CallSlice", reflect.Value.CallSlice)
	reflectAPI.value.AddMethod(reflectAPI.call)
	reflectAPI.value.AddMethod(reflectAPI.callSlice)
}

func (m importedNames) declareQueries() {
	ifaces := map[*types.Named][]*types.Func{
		reflectedType: nil, constantType: {m.method("String", constant.Value.String)},
	}
	for _, key := range slices.Sorted(maps.Keys(engine.Queries.Targets)) {
		q := engine.Queries.Targets[key]
		dot := strings.LastIndexByte(key, '.')
		name := key[dot+1:]
		if q.Form == engine.StreamQuery {
			continue
		}
		var recv *types.Var
		if q.Form == engine.MethodQuery {
			recv = types.NewVar(0, nil, "", m.lookup(q.Sig.In(0)))
		}
		sig := m.signature(q.Sig, recv)
		lib := &libraryFunction{sig, q.Run}
		if q.Selects {
			reflectAPI.selects[sig] = true
		}
		if recv == nil {
			engine.Standard[key[:dot]][key] = lib
			continue
		}
		base := recv.Type()
		if ptr, ok := base.(*types.Pointer); ok {
			base = ptr.Elem()
		}
		owner := base.(*types.Named)
		fn := types.NewFunc(0, owner.Obj().Pkg(), name, sig)
		if q.Sig.In(0).Kind() == reflect.Interface {
			queryInterfaces[name] = append(queryInterfaces[name], lib)
			if _, ok := ifaces[owner]; ok {
				ifaces[owner] = append(ifaces[owner], fn)
			}
		} else {
			owner.AddMethod(fn)
			queryMethods[fn] = q.Run
		}
	}
	for typ, methods := range ifaces {
		pkg := typ.Obj().Pkg()
		methods = append(methods, types.NewFunc(0, pkg, "sealed", types.NewSignatureType(nil, nil, nil, nil, nil, false)))
		typ.SetUnderlying(types.NewInterfaceType(methods, nil).Complete())
	}
}
