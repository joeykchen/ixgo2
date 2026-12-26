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
	Name          string `json:",omitempty"`
	Package, Type int    `json:",omitempty"`
	Tag           string `json:",omitempty"`
	Embedded      bool   `json:",omitempty"`
}

type node struct {
	Kind, Name                string  `json:",omitempty"`
	Basic                     int     `json:",omitempty"` // go/types.BasicKind
	Package, Elem, Key        int     `json:",omitempty"`
	Length                    int64   `json:",omitempty"`
	Direction                 int     `json:",omitempty"` // go/types.ChanDir
	Local, Variadic, Implicit bool    `json:",omitempty"`
	Receiver                  *field  `json:",omitempty"`
	Fields, Results, Methods  []field `json:",omitempty"`
	Embedded                  []int   `json:",omitempty"`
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
