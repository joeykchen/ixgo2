package host

import "slices"

// NativeHandle describes the script-facing storage and method set of a
// native object. The binding key supplies its package and local type name.
type NativeHandle struct {
	Embed   string
	Fields  []NativeField
	Prefix  string
	Methods []string
}

type NativeField struct{ Name, Type string }

func (h NativeHandle) Clone() NativeHandle {
	h.Fields = slices.Clone(h.Fields)
	h.Methods = slices.Clone(h.Methods)
	return h
}
