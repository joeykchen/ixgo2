package host

import (
	"fmt"
	"reflect"
	"slices"
)

// SortedNames returns the keys of a host table in lexical order.
// The table size is known, even for large generated binding sets.
func SortedNames[V any](table map[string]V) []string {
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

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
	for key, binding := range bindings {
		r.Add(key, binding)
	}
	return r
}

// Add records an explicitly supplied type. Return the keyed copy of a
// wrapped adapter so the compiler can validate it during the same pass.
func (r *BindingTypes) Add(key string, binding any) *ValueType {
	switch v := binding.(type) {
	case NativeRecord:
		if v.record != nil {
			return r.Add(key, *v.record)
		}
	case ValueType:
		if r.Values == nil {
			r.Values = make(map[string]*ValueType)
		}
		v.Key = key
		r.Values[key] = &v
		return &v
	case reflect.Type:
		if v.PkgPath() != "" && v.Name() != "" {
			if r.Named == nil {
				r.Named = make(map[string]reflect.Type)
			}
			r.Named[v.PkgPath()+"."+v.Name()] = v
		}
	}
	return nil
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
	if err := validateResolvedType(typ, registered, base, fields, label, path, name); err != nil {
		return nil, err
	}
	return typ, nil
}

func validateResolvedType(typ, registered, base reflect.Type, fields []reflect.StructField, label, path, name string) error {
	if typ == nil {
		return nil
	}
	if typ != registered && fields != nil && reflect.PointerTo(typ).NumMethod() != 0 {
		return fmt.Errorf("invalid struct type %v for %s.%s", typ, path, name)
	}
	if typ.PkgPath() != path || typ.Name() != name || typ.Kind() != base.Kind() || fields != nil && !recordFieldsMatch(typ, fields, true) {
		return fmt.Errorf("invalid %s type %v for %s.%s (%s)", label, typ, path, name, base)
	}
	return nil
}

// A dynamically named host type may not be assignable to the unnamed
// reflect.StructOf type. Compare the actual fields, including their tags.
func recordFieldsMatch(typ reflect.Type, fields []reflect.StructField, exact bool) bool {
	if typ.NumField() != len(fields) {
		return false
	}
	for i, want := range fields {
		got := typ.Field(i)
		if got.Name != want.Name || !got.IsExported() || got.Anonymous {
			return false
		}
		if got.Type.Kind() != want.Type.Kind() || exact && (got.Type != want.Type || got.Tag != want.Tag) {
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
	Declaration  *NativeValue
}

// Validate checks the native side before any script declaration is available.
// A wrapped value is opaque. Only a record exposes its fields to scripts.
func (w ValueType) Validate(key string) error {
	t := w.Type
	if t == nil || t.Kind() != reflect.Struct || t.Name() == "" || t.PkgPath() == "" || (w.Pack == nil) != (w.Unpack == nil) {
		return fmt.Errorf("invalid wrapped type %s", key)
	}
	if !w.Record {
		return nil
	}
	if w.Declaration != nil || w.Pack != nil || t.NumField() == 0 {
		return fmt.Errorf("invalid value layout %s", key)
	}
	for f := range t.Fields() {
		if !f.IsExported() || f.Anonymous || !scalarData(f.Type.Kind()) {
			return fmt.Errorf("invalid value field %s.%s", key, f.Name)
		}
	}
	return nil
}

// Check both source and image layouts before reading any fields.
func (w ValueType) Matches(fields []reflect.StructField) bool {
	return recordFieldsMatch(w.Type, fields, false)
}

// FieldPointer accepts only non-nil pointers to native storage. A custom
// address method is checked once when attaching the object.
func FieldPointer(v any) any {
	if p := reflect.ValueOf(v); p.Kind() == reflect.Pointer && !p.IsNil() {
		return v
	}
	return nil
}
