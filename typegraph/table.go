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
	Fields, Results, Methods  []field
	Embedded                  []int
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
