package compiler

import (
	"go/types"
	"reflect"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

// A libraryType contributes only a type to the imported scope. Aliases
// in different packages share its identity. No source or filesystem importer
// is needed at runtime, including when the interpreter runs under Wasm.
type libraryType struct{ typ types.Type }

// Script-visible library operations that need the active instance run
// in a normal call frame, also when used as function values.
type libraryFunction struct {
	sig *types.Signature
	run engine.NativeQuery
}

type importedNames struct {
	predefined map[string]runtime.Bindings
	pkgs       libraries
	named      map[reflect.Type]*types.Named
}

func newImportedNames() importedNames {
	return importedNames{pkgs: libraries{}, named: make(map[reflect.Type]*types.Named)}
}

// Resolve all reflected types in a compilation together. The internal
// scopes retain dependencies, but only explicit names enter script imports.
func (libs libraries) addBindings(dst, src runtime.Bindings) importedNames {
	var m importedNames
	for key, value := range src {
		t, ok := value.(reflect.Type)
		if !ok {
			dst[key] = value
			continue
		}
		if m.named == nil {
			m = newImportedNames()
			m.predefined = standard
		}
		dst[key] = libraryType{m.lookup(t)}
		path := t.PkgPath()
		if j := strings.LastIndexByte(key, '.'); j > 0 && key[:j] == path && libs[path] == nil {
			libs[path] = typePackage(t)
		}
	}
	m.complete()
	return m
}

func (m importedNames) complete() {
	for _, pkg := range m.pkgs {
		pkg.MarkComplete()
	}
}

// Reflect names retain the declaring package even when an import path
// ends with a version suffix or a script binds an alias in another package.
func typePackage(t reflect.Type) *types.Package {
	name, _, _ := strings.Cut(t.String(), ".")
	return types.NewPackage(t.PkgPath(), name)
}

func (m importedNames) declare(t reflect.Type) *types.Named {
	pkg := m.pkgs[t.PkgPath()]
	if pkg == nil {
		pkg = typePackage(t)
		m.pkgs[t.PkgPath()] = pkg
	}
	n := types.NewNamed(types.NewTypeName(0, pkg, t.Name(), nil), nil, nil)
	pkg.Scope().Insert(n.Obj())
	m.named[t] = n
	return n
}

// Follow only the signature and field types of explicitly exposed symbols.
// Intern a named type before reading fields that may point back to it.
func (m importedNames) lookup(t reflect.Type) types.Type {
	if n := m.named[t]; n != nil {
		return n
	}
	path := t.PkgPath()
	if path == "" {
		if t == reflect.TypeFor[any]() {
			return types.Universe.Lookup("any").Type()
		}
		if obj := types.Universe.Lookup(t.Name()); obj != nil {
			return obj.Type()
		}
		return m.underlying(t)
	}
	if path == "unsafe" && t.Kind() == reflect.UnsafePointer {
		return types.Typ[types.UnsafePointer]
	}
	if v, ok := m.predefined[path][path+"."+t.Name()].(libraryType); ok {
		return v.typ
	}
	n := m.declare(t)
	n.SetUnderlying(m.underlying(t))
	return n
}

func (m importedNames) underlying(t reflect.Type) types.Type {
	switch t.Kind() {
	case reflect.Pointer:
		return types.NewPointer(m.lookup(t.Elem()))
	case reflect.UnsafePointer:
		return types.Typ[types.UnsafePointer]
	case reflect.Map:
		return types.NewMap(m.lookup(t.Key()), m.lookup(t.Elem()))
	case reflect.Chan:
		dir := types.SendRecv
		switch t.ChanDir() {
		case reflect.RecvDir:
			dir = types.RecvOnly
		case reflect.SendDir:
			dir = types.SendOnly
		}
		return types.NewChan(dir, m.lookup(t.Elem()))
	case reflect.Interface:
		methods := make([]*types.Func, t.NumMethod())
		for i := range methods {
			f := t.Method(i)
			methods[i] = types.NewFunc(0, m.pkgs[f.PkgPath], f.Name, m.signature(f.Type, nil))
		}
		return types.NewInterfaceType(methods, nil).Complete()
	case reflect.Array:
		return types.NewArray(m.lookup(t.Elem()), int64(t.Len()))
	case reflect.Slice:
		return types.NewSlice(m.lookup(t.Elem()))
	case reflect.Func:
		return m.signature(t, nil)
	case reflect.Struct:
		fields := make([]*types.Var, t.NumField())
		var tags []string
		for i := range fields {
			f := t.Field(i)
			fields[i] = types.NewField(0, m.pkgs[f.PkgPath], f.Name, m.lookup(f.Type), f.Anonymous)
			if f.Tag != "" {
				if tags == nil {
					tags = make([]string, len(fields))
				}
				tags[i] = string(f.Tag)
			}
		}
		return types.NewStruct(fields, tags)
	}
	if obj := types.Universe.Lookup(t.Kind().String()); obj != nil {
		return obj.Type()
	}
	panic("unsupported library type " + t.String())
}

func (m importedNames) signature(t reflect.Type, recv *types.Var) *types.Signature {
	tuple := func(start, n int, at func(int) reflect.Type) *types.Tuple {
		params := make([]*types.Var, n-start)
		for i := range params {
			params[i] = types.NewVar(0, nil, "", m.lookup(at(start+i)))
		}
		return types.NewTuple(params...)
	}
	first := 0
	if recv != nil {
		first = 1
	}
	return types.NewSignatureType(recv, nil, nil, tuple(first, t.NumIn(), t.In), tuple(0, t.NumOut(), t.Out), t.IsVariadic())
}

func (m importedNames) method(name string, expr any) *types.Func {
	t := reflect.TypeOf(expr)
	recv := m.named[t.In(0)]
	sig := m.signature(t, types.NewVar(0, nil, "", recv))
	return types.NewFunc(0, recv.Obj().Pkg(), name, sig)
}

// Register the named type and its field layout without granting access to
// host values, constructors, methods or other package declarations.
func declaredType[T any]() libraryType {
	m := newImportedNames()
	t := m.lookup(reflect.TypeFor[T]())
	m.complete()
	return libraryType{t}
}
