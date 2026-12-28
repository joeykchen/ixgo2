package host

import "slices"

// NativeHandle describes the script-facing storage and method set of a
// native object. The binding key supplies its package and local type name.
type NativeHandle struct {
	Access  NativeAccess
	Init    string
	Embed   string
	Fields  []NativeField
	Methods []NativeMethodSet
}

// NativeMethodSet groups handle methods with the same script projection.
type NativeMethodSet struct {
	Prefix, Interface, Unwrap, Result string
	Inputs, Names                     []string
}

type NativeAccess uint8

const (
	OptionalHandle NativeAccess = iota + 1
	ManagedHandle
)

type NativeField struct{ Name, Type, View string }

func (h NativeHandle) Clone() NativeHandle {
	h.Fields = slices.Clone(h.Fields)
	h.Methods = slices.Clone(h.Methods)
	for i := range h.Methods {
		h.Methods[i].Inputs = slices.Clone(h.Methods[i].Inputs)
		h.Methods[i].Names = slices.Clone(h.Methods[i].Names)
	}
	return h
}

// NativeRecord names the fields of a flat script value in adapter order.
// The optional player binding identifies the corresponding native Go value.
type NativeRecord struct {
	Pack    string
	Pointer bool
	Fields  []string
	record  *ValueType
}

func (r NativeRecord) Bind(binding any) NativeRecord {
	w, _ := binding.(ValueType)
	if !w.Record {
		w = ValueType{}
	}
	r.record = &w
	return r
}

func (r NativeRecord) Clone() NativeRecord {
	r.Fields = slices.Clone(r.Fields)
	return r
}

// NativeValue supplies method declarations for a single-field wrapped type.
type NativeValue struct {
	Prefix  string
	Methods []NativeMethod
}

type NativeMethod struct {
	Name               string
	Pointer, Writeback bool
	Result, Unwrap     string
}

// Bind augments a player binding in the compiler's copy of the table.
// Invalid or missing bindings are diagnosed with their key by Validate.
func (v NativeValue) Bind(wrapped any) any {
	w, _ := wrapped.(ValueType)
	w.Declaration = &v
	return w
}

func (w ValueType) Clone() ValueType {
	if w.Declaration != nil {
		v := *w.Declaration
		v.Methods = slices.Clone(v.Methods)
		w.Declaration = &v
	}
	return w
}
