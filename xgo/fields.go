package xgo

import (
	"fmt"
	"go/types"
	"strings"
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

func (f *ClassFields) bindings(c Class, cloning bool) (args, clone string) {
	if f == nil {
		return "", ""
	}
	var pairs, copies strings.Builder
	for _, field := range c.Fields {
		name := field.Name()
		switch t := types.Unalias(field.Type()).(type) {
		case *types.Named:
			obj := t.Obj()
			if obj.Pkg() == nil {
				continue
			}
			rule, ok := f.Named[obj.Pkg().Path()+"."+obj.Name()]
			if !ok {
				continue
			}
			fmt.Fprintf(&pairs, ",%q,s.%s.%s()", name, name, rule.Pointer)
			if cloning && rule.Clone != "" {
				fmt.Fprintf(&copies, "next.%s.%s()\n", name, rule.Clone)
			}
			continue
		case *types.Basic:
			switch t.Kind() {
			case types.Int, types.Float64, types.String, types.Bool:
			default:
				continue
			}
		case *types.Interface:
			if !t.Empty() {
				continue
			}
		default:
			continue
		}
		if f.Scalar != "" {
			fmt.Fprintf(&pairs, ",%q,%s(&s.%s)", name, f.Scalar, name)
		}
	}
	return pairs.String(), copies.String()
}
