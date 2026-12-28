package xgo

import (
	"go/types"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

// ClassFields selects the fields shared with the host.
// Named keys are full import paths followed by "." and the type name.
// Aliases use their original type. Other fields are left alone.
type ClassFields struct {
	Named map[string]ClassField

	// VM mounts normally register scalar addresses and project groups.
	// A host can omit either while retaining named value copy methods.
	SkipScalars bool
	SkipGroups  bool
}

// ClassField names methods of a registered field. Pointer returns its
// storage. Clone, if present, detaches the copy before it is registered.
// A VM lifecycle may supply Clone alone to keep the field private.
type ClassField struct {
	Pointer string
	Clone   string
}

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
