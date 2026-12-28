package xgo

import (
	"fmt"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

// ClassFields selects the name and storage pairs passed to Register.
// Scalar is a trusted function expression accepting the address of an
// int, float64, string, bool or any field in a source lifecycle. VM
// lifecycles access those fields directly unless SkipScalars is set.
// Named keys are full import paths followed by "." and the type name.
// Aliases use their original type. Other fields are left alone.
type ClassFields struct {
	Scalar string                `json:"scalar,omitempty"`
	Named  map[string]ClassField `json:"named,omitempty"`

	// VM mounts normally register scalar addresses and project groups.
	// A host can omit either while retaining named value copy methods.
	SkipScalars bool `json:"-"`
	SkipGroups  bool `json:"-"`
}

// ClassField names methods of a registered field. Pointer returns its
// storage. Clone, if present, detaches the copy before it is registered.
// A VM lifecycle may supply Clone alone to keep the field private.
type ClassField struct {
	Pointer string `json:"pointer"`
	Clone   string `json:"clone,omitempty"`
}

// Both lifecycle paths share field selection. VM mounts share scalars
// directly. Source lifecycles require an explicit scalar accessor.
func (f *ClassFields) selectFields(c Class, clone bool) []dynamic.ClassField {
	if f == nil {
		return nil
	}
	var fields []dynamic.ClassField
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
			if clone {
				v.Clone = rule.Clone
			}
			if v.Pointer == "" && v.Clone == "" {
				continue
			}
		case *types.Basic:
			if f.SkipScalars {
				continue
			}
			switch t.Kind() {
			case types.Int, types.Float64, types.String, types.Bool:
				v.Type = t.Name()
			default:
				continue
			}
		case *types.Interface:
			if f.SkipScalars || !t.Empty() {
				continue
			}
			v.Type = "any"
		default:
			continue
		}
		fields = append(fields, v)
	}
	return fields
}

func (f *ClassFields) bindings(c Class, meta *dynamic.Class, record bool) (args, clone string) {
	var pairs, copies strings.Builder
	for _, v := range f.selectFields(c, meta.CanClone) {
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
