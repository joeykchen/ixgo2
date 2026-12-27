package bytecode

// ClassPlan is immutable project metadata stored with class-aware programs.
// It contains names and field descriptors only. Runtime callbacks and handles
// stay in the host and are never serialized.
type ClassPlan struct {
	Root       Class
	Works      []Class
	Groups     []ClassGroup
	Factory    string
	CustomMain bool
	WorkArgs   bool
}

type Class struct {
	Name, Base string
	MethodOnly bool
	CanClone   bool
	Fields     []ClassField
}

type ClassField struct {
	Name, Type     string
	Pointer, Clone string
}

type ClassGroup struct{ Field, Class string }

// Clone returns an independent metadata copy. It intentionally copies only
// immutable strings and slices, keeping program and instance views isolated.
func (p *ClassPlan) Clone() *ClassPlan {
	if p == nil {
		return nil
	}
	out := *p
	out.Root.Fields = append([]ClassField(nil), p.Root.Fields...)
	out.Works = append([]Class(nil), p.Works...)
	for i := range out.Works {
		out.Works[i].Fields = append([]ClassField(nil), p.Works[i].Fields...)
	}
	out.Groups = append([]ClassGroup(nil), p.Groups...)
	return &out
}
