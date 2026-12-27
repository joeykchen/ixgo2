package reflectx

import "reflect"

// Type describes a script or Go type without exposing VM storage.
type Type interface {
	String() string
	Name() string
	PkgPath() string
	Comparable() bool
}

// ScriptType stores type identity and fields independent of their VM layout.
type ScriptType struct {
	Display, TypeName, Path string
	IsComparable            bool
	ReflectKind             reflect.Kind
	Elem                    Type
	Fields                  []Field
}

func (t *ScriptType) Kind() reflect.Kind { return t.ReflectKind }
func (t *ScriptType) String() string     { return t.Display }
func (t *ScriptType) Name() string       { return t.TypeName }
func (t *ScriptType) PkgPath() string    { return t.Path }
func (t *ScriptType) Comparable() bool   { return t.IsComparable }

// Indirect describes the unnamed pointer or slice of a script type.
type Indirect struct {
	Elem    Type
	Pointer bool
}

func (t Indirect) Kind() reflect.Kind {
	if t.Pointer {
		return reflect.Pointer
	}
	return reflect.Slice
}
func (t Indirect) String() string {
	if t.Pointer {
		return "*" + t.Elem.String()
	}
	return "[]" + t.Elem.String()
}
func (Indirect) Name() string       { return "" }
func (Indirect) PkgPath() string    { return "" }
func (t Indirect) Comparable() bool { return t.Pointer }

func Elem(t Type) Type {
	switch v := t.(type) {
	case reflect.Type:
		return v.Elem()
	case Indirect:
		return v.Elem
	case *ScriptType:
		if v.Elem != nil {
			return v.Elem
		}
	}
	panic("reflect: Elem of invalid type " + t.String())
}

func Kind(t Type) reflect.Kind { return t.(interface{ Kind() reflect.Kind }).Kind() }

func pointerTarget(t Type) (Type, bool) {
	if Kind(t) == reflect.Pointer {
		return Elem(t), true
	}
	return t, false
}

func SliceArrayTarget(src, t Type) Type {
	if Kind(src) != reflect.Slice {
		return nil
	}
	if target, ok := pointerTarget(t); ok {
		t = target
	}
	if Kind(t) == reflect.Array {
		return t
	}
	return nil
}
