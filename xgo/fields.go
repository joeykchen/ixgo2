package xgo

import (
	"fmt"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

// ClassFields selects the name and storage pairs passed to Register.
// Scalar is a trusted function expression accepting the address of an
// int, float64, string, bool or any field. Omit it to skip scalar fields.
// Named keys are full import paths followed by "." and the type name.
// Aliases use their original type. Other fields are left alone.
type ClassFields struct {
	Scalar string                `json:"scalar,omitempty"`
	Named  map[string]ClassField `json:"named,omitempty"`
}

// ClassField names methods of a registered field. Pointer returns its
// storage. Clone, if present, detaches the copy before it is registered.
type ClassField struct {
	Pointer string `json:"pointer"`
	Clone   string `json:"clone,omitempty"`
}

// Generate registration and the optional host description in the same
// pass. Unregistered fields never appear in the detached field list.
func (f *ClassFields) bindings(c Class, meta *dynamic.Class, record bool) (args, clone string) {
	if f == nil {
		return "", ""
	}
	var pairs, copies strings.Builder
	for _, field := range c.Fields {
		v := dynamic.ClassField{Name: field.Name()}
		switch t := types.Unalias(field.Type()).(type) {
		case *types.Named:
			obj := t.Obj()
			if obj.Pkg() == nil {
				continue
			}
			v.Type = obj.Pkg().Path() + "." + obj.Name()
			rule, ok := f.Named[v.Type]
			if !ok {
				continue
			}
			v.Pointer = rule.Pointer
			if meta.CanClone {
				v.Clone = rule.Clone
			}
		case *types.Basic:
			switch t.Kind() {
			case types.Int, types.Float64, types.String, types.Bool:
				v.Type = t.Name()
			default:
				continue
			}
		case *types.Interface:
			if !t.Empty() {
				continue
			}
			v.Type = "any"
		default:
			continue
		}
		if v.Pointer != "" {
			fmt.Fprintf(&pairs, ",%q,s.%s.%s()", v.Name, v.Name, v.Pointer)
		} else if f.Scalar != "" {
			fmt.Fprintf(&pairs, ",%q,%s(&s.%s)", v.Name, f.Scalar, v.Name)
		} else {
			continue
		}
		if v.Clone != "" {
			fmt.Fprintf(&copies, "next.%s.%s()\n", v.Name, v.Clone)
		}
		if record {
			meta.Fields = append(meta.Fields, v)
		}
	}
	return pairs.String(), copies.String()
}
