package gen

import (
	"fmt"
	"go/token"
	"reflect"
)

// Handle adds a live receiver. T must be an exported interface or a pointer
// to an exported struct. To also accept T in function arguments or results,
// list it separately in [Package.Handles].
func Handle[T any](p *Package, obj Object) error {
	t := reflect.TypeFor[T]()
	switch {
	case t.Kind() == reflect.Pointer && t.Name() == "" && t.Elem().Kind() == reflect.Struct:
		t = t.Elem()
	case t.Kind() != reflect.Interface:
		return fmt.Errorf("gen.Handle: expected a struct pointer or interface, got %s", t)
	}
	if obj.Value || obj.Watch || obj.Payload != "" || obj.Clone != "" || len(obj.Mutating) != 0 {
		return fmt.Errorf("gen.Handle: conflicting value rule for %s", t)
	}
	return p.add(t, obj)
}

// Value adds an exported struct receiver with value semantics.
func Value[T any](p *Package, obj Object) error {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("gen.Value: expected a struct, got %s", t)
	}
	if obj.Storage != nil {
		return fmt.Errorf("gen.Value: conflicting handle storage for %s", t)
	}
	obj.Value = true
	return p.add(t, obj)
}

func (p *Package) add(t reflect.Type, obj Object) error {
	if p == nil {
		return fmt.Errorf("gen: missing binding group")
	}
	name, path := t.Name(), t.PkgPath()
	if path == "" || !token.IsIdentifier(name) || !token.IsExported(name) {
		return fmt.Errorf("gen: expected an exported non-generic type, got %s", t)
	}
	if p.Path != "" && p.Path != path {
		return fmt.Errorf("gen: %s belongs to %q, not %q", name, path, p.Path)
	}
	if _, ok := p.Objects[name]; ok {
		return fmt.Errorf("gen: duplicate receiver %s.%s", path, name)
	}
	if p.Objects == nil {
		p.Objects = make(map[string]Object)
	}
	p.Path = path
	p.Objects[name] = obj
	return nil
}
