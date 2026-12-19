// Package typetable holds serialized Go declarations shared by the compiler
// and the bytecode runtime. It has no dependency on the Go type checker.
package typetable

import "fmt"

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

// The basic codes are part of the typegraph wire format. The runtime can
// validate them without importing go/types.
const (
	DebugUnsafePointer = 18
	DebugLastBasic     = 25
	MaxDebugParams     = 128
)

// ValidateDebug restricts debug declarations to basic types and fixed
// signatures over them, without constructing Go type-checker objects.
func (t *Table) ValidateDebug() error {
	if len(t.Packages) != 0 {
		return fmt.Errorf("ixgo2: invalid debug packages")
	}
	basic := func(f Field) bool {
		return f.Package == 0 && f.Type > 0 && f.Type <= len(t.Nodes) && t.Nodes[f.Type-1].Kind == "basic"
	}
	for i := range t.Nodes {
		n := &t.Nodes[i]
		if n.Package != 0 || n.Local {
			return fmt.Errorf("ixgo2: invalid debug type")
		}
		switch n.Kind {
		case "basic":
			if n.Basic <= 0 || n.Basic > DebugLastBasic || n.Basic == DebugUnsafePointer {
				return fmt.Errorf("ixgo2: invalid debug basic type")
			}
		case "signature":
			if n.Variadic || n.Receiver != nil || n.InterfaceReceiver != nil || len(n.Fields)+len(n.Results) > MaxDebugParams {
				return fmt.Errorf("ixgo2: invalid debug signature")
			}
			for _, f := range n.Fields {
				if !basic(f) {
					return fmt.Errorf("ixgo2: invalid debug parameter")
				}
			}
			for _, f := range n.Results {
				if !basic(f) {
					return fmt.Errorf("ixgo2: invalid debug result")
				}
			}
		default:
			return fmt.Errorf("ixgo2: invalid debug type %q", n.Kind)
		}
	}
	return nil
}
