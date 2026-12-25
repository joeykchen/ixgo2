// Package typegraph encodes and reconstructs concrete Go types.
package typegraph

import "fmt"

// Table stores type declarations as data that can be saved with encoding/json
// or encoding/gob. References are one-based. Zero means nil.
type Table struct {
	Roots    []int
	Nodes    []node
	Packages []pkg
}

type pkg struct{ Path, Name string }

type field struct {
	Name          string
	Package, Type int
	Tag           string
	Embedded      bool
}

type node struct {
	Kind, Name                string
	Basic                     int // go/types.BasicKind
	Package, Elem, Key        int
	Length                    int64
	Direction                 int // go/types.ChanDir
	Local, Variadic, Implicit bool
	Receiver                  *field
	// Older readers supply an anonymous receiver for interface methods.
	InterfaceReceiver        *field `json:",omitempty"`
	Fields, Results, Methods []field
	Embedded                 []int
}

func receiver(n *node) *field {
	if n.InterfaceReceiver != nil {
		if n.Receiver != nil {
			reject("ambiguous signature receiver")
		}
		return n.InterfaceReceiver
	}
	return n.Receiver
}

type invalid string

func reject(f string, args ...any) { panic(invalid(fmt.Sprintf(f, args...))) }
func catch(err *error) {
	if v := recover(); v != nil {
		if why, ok := v.(invalid); ok {
			*err = fmt.Errorf("typegraph: %s", why)
			return
		}
		panic(v)
	}
}
