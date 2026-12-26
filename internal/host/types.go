package host

import (
	"fmt"
	"reflect"
)

type TypeResolver func(path, name string, base reflect.Type) reflect.Type

type BindingTypes struct {
	ScalarType, StructType TypeResolver
	Named                  map[string]reflect.Type
	Values                 map[string]*ValueType
}

// A type explicitly supplied by the host already identifies its declaration,
// including when the script imports it under an alias.
func ResolveTypes(bindings map[string]any, scalar, record TypeResolver) BindingTypes {
	r := BindingTypes{ScalarType: scalar, StructType: record}
	for key, v := range bindings {
		if w, ok := v.(ValueType); ok {
			if r.Values == nil {
				r.Values = make(map[string]*ValueType)
			}
			w.Key = key
			r.Values[key] = &w
			continue
		}
		if t, ok := v.(reflect.Type); ok && t.PkgPath() != "" && t.Name() != "" {
			if r.Named == nil {
				r.Named = make(map[string]reflect.Type)
			}
			r.Named[t.PkgPath()+"."+t.Name()] = t
		}
	}
	return r
}

// Source and bytecode must apply identical identity and layout checks.
// A nil result is optional during compilation but cannot replace a type
// already used by an exported program. A non-nil fields slice describes
// a struct (including the empty struct), otherwise base is the scalar type.
func (r BindingTypes) Resolve(path, name string, base reflect.Type, fields []reflect.StructField) (typ reflect.Type, err error) {
	label, resolve := "scalar", r.ScalarType
	if fields != nil {
		label, resolve = "struct", r.StructType
	}
	registered := r.Named[path+"."+name]
	if registered == nil && resolve == nil {
		return nil, nil
	}
	defer func() {
		if r := recover(); r != nil {
			typ = nil
			err = fmt.Errorf("binding %s %s.%s: %v", label, path, name, r)
		}
	}()
	if fields != nil {
		base = reflect.StructOf(fields)
	}
	if resolve != nil {
		typ = resolve(path, name, base)
	}
	if typ == nil {
		typ = registered
	}
	if typ != nil && typ != registered && fields != nil && reflect.PointerTo(typ).NumMethod() != 0 {
		return nil, fmt.Errorf("invalid struct type %v for %s.%s", typ, path, name)
	}
	if typ != nil && (typ.PkgPath() != path || typ.Name() != name || typ.Kind() != base.Kind() || fields != nil && !sameRecordType(typ, fields)) {
		return nil, fmt.Errorf("invalid %s type %v for %s.%s (%s)", label, typ, path, name, base)
	}
	return typ, nil
}

// A dynamically named host type may not be assignable to the unnamed
// reflect.StructOf type. Compare the actual fields, including their tags.
func sameRecordType(typ reflect.Type, fields []reflect.StructField) bool {
	if typ.NumField() != len(fields) {
		return false
	}
	for j, want := range fields {
		f := typ.Field(j)
		if f.Name != want.Name || !f.IsExported() || f.Type != want.Type || f.Anonymous || f.Tag != want.Tag {
			return false
		}
	}
	return true
}

// ValueType relates a script declaration to the exact Go type at the host
// boundary. A Go alias can have a different import path and type name.
type ValueType struct {
	Key          string
	Type         reflect.Type
	Record       bool
	Pack, Unpack func(any) any
}

func (w ValueType) Valid() bool {
	return w.Type != nil && w.Type.Kind() == reflect.Struct && w.Type.Name() != "" && w.Type.PkgPath() != "" && (w.Pack == nil) == (w.Unpack == nil)
}

// Check both source and image layouts before reading any fields.
func (w ValueType) Matches(fields []reflect.StructField) bool {
	if len(fields) == 0 || w.Type.NumField() != len(fields) {
		return false
	}
	for i, f := range fields {
		goField := w.Type.Field(i)
		if !goField.IsExported() || goField.Anonymous || goField.Name != f.Name || goField.Type.Kind() != f.Type.Kind() {
			return false
		}
	}
	return true
}
