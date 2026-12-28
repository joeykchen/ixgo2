package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

func (q *querySet) bindTypeConstructors() {
	q.function("reflect.ArrayOf", reflect.TypeOf(reflect.ArrayOf), func(i *Instance, r []Slot) {
		r[0] = Slot{X: i.arrayOf(r[0].I, r[1].X.(Type))}
	})
	q.function("reflect.MapOf", reflect.TypeOf(reflect.MapOf), func(i *Instance, r []Slot) {
		r[0] = Slot{X: i.mapOf(r[0].X.(Type), r[1].X.(Type))}
	})
	q.function("reflect.StructOf", reflect.TypeOf(reflect.StructOf), func(i *Instance, r []Slot) {
		r[0] = Slot{X: i.structOf(sliceOf[Slot](r[0].X))}
	})
}

// Native reflect constructors intern types for the life of the process.
// Bound both the input metadata and distinct results per instance.
const (
	maxTypeText         = 64 << 10
	maxConstructedTypes = 1024
)

type constructedTypes map[reflect.Type]struct{}

func (i *Instance) nativeType(text int, match func(reflect.Type) bool, create func() reflect.Type) reflect.Type {
	if text > maxTypeText {
		panic("reflect: type description too long")
	}
	// At capacity allow existing types, without interning a new one first.
	if len(i.constructed) >= maxConstructedTypes {
		for t := range i.constructed {
			if match(t) {
				return t
			}
		}
		panic("reflect: dynamic type limit exceeded")
	}
	t := create()
	if i.constructed == nil {
		i.constructed = make(constructedTypes)
	}
	i.constructed[t] = struct{}{}
	return t
}

func checkCompositeSize(n int, size uintptr) {
	if n > 0 && size > uintptr(maxByteLength)/uintptr(n) {
		panic("reflect: composite size exceeds limit")
	}
}

func (i *Instance) arrayOf(n int, elem Type) Type {
	if n < 0 || int64(n) > ArrayLimit(elem == reflect.TypeFor[byte]()) {
		panic("reflect.ArrayOf: invalid array length")
	}
	if t, ok := elem.(reflect.Type); ok {
		checkCompositeSize(n, t.Size())
		return i.nativeType(len(t.String()), func(v reflect.Type) bool {
			return v.Kind() == reflect.Array && v.Len() == n && v.Elem() == t
		}, func() reflect.Type { return reflect.ArrayOf(n, t) })
	}
	for view, d := range i.program.code.Reflected {
		if d.Kind.IsArray() && d.Kind.ArrayLen() == n && d.Elem.View == elem && view.Name() == "" {
			return view
		}
	}
	panic("reflect.ArrayOf: unavailable script array type")
}

func (i *Instance) mapOf(key, elem Type) Type {
	if !key.Comparable() {
		panic("reflect.MapOf: invalid key type " + key.String())
	}
	for view, d := range i.program.code.Reflected {
		if d.Kind.IsMap() && d.MapKey.View == key && d.Elem.View == elem && view.Name() == "" {
			return view
		}
	}
	k, kok := key.(reflect.Type)
	e, eok := elem.(reflect.Type)
	if !kok || !eok {
		panic("reflect.MapOf: unavailable script map type")
	}
	return i.nativeType(len(k.String())+len(e.String()), func(v reflect.Type) bool {
		return v.Kind() == reflect.Map && v.Key() == k && v.Elem() == e
	}, func() reflect.Type { return reflect.MapOf(k, e) })
}

// Read only the fields used by StructOf. The host computes offsets and indices.
func scriptStructField(slot Slot) reflectx.Field {
	f := slot.X.(Fields)
	t, ok := storage.Read(f[2]).X.(Type)
	if !ok {
		panic("reflect.StructOf: field has no type")
	}
	return reflectx.Field{StructField: reflect.StructField{
		Name: storage.Read(f[0]).Text(), PkgPath: storage.Read(f[1]).Text(),
		Tag: reflect.StructTag(storage.Read(f[3]).Text()), Anonymous: storage.Read(f[6]).Bool(),
	}, View: t}
}

func (i *Instance) structOf(fields []Slot) Type {
	if len(fields) > maxTypeText/8 {
		panic("reflect.StructOf: too many fields")
	}
	desc := &reflectx.ScriptType{ReflectKind: reflect.Struct, Fields: make([]reflectx.Field, len(fields))}
	for j, slot := range fields {
		f := scriptStructField(slot)
		if f.Anonymous && f.PkgPath != "" {
			panic("reflect.StructOf: anonymous field with package path")
		}
		desc.Fields[j] = f
	}
	sameFields := func(view Type) bool {
		return reflectx.IdenticalFields(view, desc, false, func(x, y reflectx.Type) bool { return x == y })
	}
	for view, d := range i.program.code.Reflected {
		if d.Kind == Structure && view.Name() == "" && sameFields(view) {
			return view
		}
	}
	native := make([]reflect.StructField, len(fields))
	var size uintptr
	text := 0
	for j, f := range desc.Fields {
		t, ok := f.View.(reflect.Type)
		if !ok {
			panic("reflect.StructOf: unavailable script field type")
		}
		text += len(f.Name) + len(f.PkgPath) + len(f.Tag) + len(t.String())
		if text > maxTypeText || t.Size() > uintptr(maxByteLength)-size {
			panic("reflect.StructOf: struct size exceeds limit")
		}
		size += t.Size()
		native[j] = f.StructField
		native[j].Type = t
	}
	t := i.nativeType(text, func(t reflect.Type) bool {
		return t.Kind() == reflect.Struct && sameFields(t)
	}, func() reflect.Type { return reflect.StructOf(native) })
	checkCompositeSize(1, t.Size())
	return t
}
