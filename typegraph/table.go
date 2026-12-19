// Package typegraph encodes and reconstructs concrete Go types.
package typegraph

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/typetable"
)

// Table stores type declarations as data that can be saved with encoding/json
// or encoding/gob. References are one-based. Zero means nil.
type Table typetable.Table

type node = typetable.Node
type field = typetable.Field
type pkg = typetable.Package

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
