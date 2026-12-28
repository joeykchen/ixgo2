package xgo

import (
	"go/types"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

// ClassFields selects the fields shared with the host.
// Named keys are full import paths followed by "." and the type name.
// Explicit rules take priority, including an empty rule to hide a type.
// Otherwise integers, floats, strings, booleans and empty interfaces
// expose a pointer to their underlying type.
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
// Group capture and publication skip zero values before attachment.
// Fork calls Clone even if the attached field still holds its zero value.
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
		t := types.Unalias(field.Type())
		if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil {
			key := named.Obj().Pkg().Path() + "." + named.Obj().Name()
			if rule, ok := f.Named[key]; ok {
				if !clone {
					rule.Clone = ""
				}
				if rule.Pointer != "" || rule.Clone != "" {
					fields = append(fields, dynamic.ClassField{Name: field.Name(), Type: key, Pointer: rule.Pointer, Clone: rule.Clone})
				}
				continue
			}
		}
		if !f.SkipScalars {
			if name := scalarFieldType(t); name != "" {
				fields = append(fields, dynamic.ClassField{Name: field.Name(), Type: name})
			}
		}
	}
	return fields
}

func scalarFieldType(t types.Type) string {
	switch t := t.Underlying().(type) {
	case *types.Basic:
		if t.Info()&(types.IsInteger|types.IsFloat|types.IsBoolean|types.IsString) != 0 {
			return types.Typ[t.Kind()].Name() // byte and rune use uint8 and int32
		}
	case *types.Interface:
		if t.Empty() {
			return "any"
		}
	}
	return ""
}
