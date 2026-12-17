// Package abi describes script types using their language-level layout.
package abi

import (
	"reflect"
	"unsafe"
)

func Escape[T any](value T) T { return value }

type Kind uint8

const (
	Invalid Kind = iota
	Bool
	Int
	Int8
	Int16
	Int32
	Int64
	Uint
	Uint8
	Uint16
	Uint32
	Uint64
	Uintptr
	Float32
	Float64
	Complex64
	Complex128
	Array
	Chan
	Func
	Interface
	Map
	Pointer
	Slice
	String
	Struct
	UnsafePointer
)

var names = [...]string{
	"invalid", "bool", "int", "int8", "int16", "int32", "int64",
	"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
	"float32", "float64", "complex64", "complex128", "array", "chan",
	"func", "interface", "map", "ptr", "slice", "string", "struct", "unsafe.Pointer",
}

func (k Kind) String() string {
	if int(k) >= len(names) {
		return "invalid"
	}
	return names[k]
}

type Type struct {
	Size_  uintptr
	Align_ uint8
	kind   Kind
}

func (t *Type) Size() uintptr { return t.Size_ }
func (t *Type) Align() int    { return int(t.Align_) }
func (t *Type) Kind() Kind    { return t.kind }

var types = make(map[reflect.Type]*Type)
var lock = make(chan bool, 1)

// A script may suspend between a lookup and an insertion.
func TypeFor[T any]() *Type {
	r := reflect.TypeFor[T]()
	lock <- true
	t := types[r]
	if t == nil {
		var zero T
		t = &Type{Size_: unsafe.Sizeof(zero), Align_: uint8(unsafe.Alignof(zero)), kind: Kind(r.Kind())}
		types[r] = t
	}
	<-lock
	return t
}
