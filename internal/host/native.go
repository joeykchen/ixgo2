package host

import "slices"

// NativeHandle describes the script-facing storage and method set of a
// native object. The binding key supplies its package and local type name.
type NativeHandle struct {
	Accessors bool
	Embed     string
	Fields    []NativeField
	Methods   []NativeMethodSet
}

// NativeMethodSet groups handle methods with the same script projection.
type NativeMethodSet struct {
	Prefix, Interface, Unwrap, Result string
	Names                             []string
}

type NativeField struct{ Name, Type string }

func (h NativeHandle) Clone() NativeHandle {
	h.Fields = slices.Clone(h.Fields)
	h.Methods = slices.Clone(h.Methods)
	for i := range h.Methods {
		h.Methods[i].Names = slices.Clone(h.Methods[i].Names)
	}
	return h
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
