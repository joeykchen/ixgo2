// Package typetable holds serialized Go declarations shared by the compiler
// and the bytecode runtime. It has no dependency on the Go type checker.
package typetable

// Table uses one-based references. Zero represents a missing reference.
type Table struct {
	Roots    []int
	Nodes    []Node
	Packages []Package
}

type Package struct{ Path, Name string }

type Field struct {
	Name          string
	Package, Type int
	Tag           string
	Embedded      bool
}

type Node struct {
	Kind, Name                string
	Basic                     int // go/types.BasicKind
	Package, Elem, Key        int
	Length                    int64
	Direction                 int // go/types.ChanDir
	Local, Variadic, Implicit bool
	Receiver                  *Field
	// Older readers supply an anonymous receiver for interface methods.
	InterfaceReceiver        *Field `json:",omitempty"`
	Fields, Results, Methods []Field
	Embedded                 []int
}
