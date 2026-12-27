package bytecode

import "fmt"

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

func (c Class) clone() Class {
	c.Fields = append([]ClassField(nil), c.Fields...)
	return c
}

// FindClass returns a detached class descriptor by its declared name.
func (p *ClassPlan) FindClass(name string) (Class, bool) {
	if p == nil || name == "" {
		return Class{}, false
	}
	if p.Root.Name == name {
		return p.Root.clone(), true
	}
	for _, class := range p.Works {
		if class.Name == name {
			return class.clone(), true
		}
	}
	return Class{}, false
}

// FindGroup returns the class group published through field.
func (p *ClassPlan) FindGroup(field string) (ClassGroup, bool) {
	if p == nil || field == "" {
		return ClassGroup{}, false
	}
	for _, group := range p.Groups {
		if group.Field == field {
			return group, true
		}
	}
	return ClassGroup{}, false
}

// Validate checks the invariants required by runtime class adapters.
// It does not inspect host callbacks, which are intentionally outside images.
func (p *ClassPlan) Validate() error {
	if p == nil {
		return nil
	}
	if p.Root.Name == "" {
		return fmt.Errorf("ixgo2: class plan has no root class")
	}
	seen := map[string]bool{p.Root.Name: true}
	checkClass := func(class Class) error {
		if class.Name == "" {
			return fmt.Errorf("ixgo2: class plan contains an unnamed class")
		}
		if seen[class.Name] {
			return fmt.Errorf("ixgo2: duplicate class %q", class.Name)
		}
		seen[class.Name] = true
		fields := make(map[string]bool, len(class.Fields))
		for _, field := range class.Fields {
			if field.Name == "" || fields[field.Name] {
				return fmt.Errorf("ixgo2: invalid field %q on class %q", field.Name, class.Name)
			}
			fields[field.Name] = true
		}
		return nil
	}
	for _, class := range p.Works {
		if err := checkClass(class); err != nil {
			return err
		}
	}
	for _, group := range p.Groups {
		if group.Field == "" || group.Class == "" {
			return fmt.Errorf("ixgo2: invalid class group")
		}
		if !seen[group.Class] {
			return fmt.Errorf("ixgo2: group %q refers to unknown class %q", group.Field, group.Class)
		}
	}
	return nil
}

// Clone returns an independent metadata copy. It intentionally copies only
// immutable strings and slices, keeping program and instance views isolated.
func (p *ClassPlan) Clone() *ClassPlan {
	if p == nil {
		return nil
	}
	out := *p
	out.Root = p.Root.clone()
	out.Works = append([]Class(nil), p.Works...)
	for i := range out.Works {
		out.Works[i] = p.Works[i].clone()
	}
	out.Groups = append([]ClassGroup(nil), p.Groups...)
	return &out
}
