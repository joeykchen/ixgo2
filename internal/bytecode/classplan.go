package bytecode

import (
	"fmt"
	"iter"
	"slices"
	"strings"
)

// ClassPlan is immutable project metadata stored with class-aware programs.
// The compiler resolves field slots and optional, one-based method references.
// Native objects and live callbacks never enter the image.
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

	// TypeID identifies *Class after linking. The compiler accepts zero
	// while resolving the class plan. Images require linked classes.
	TypeID, Width, BaseIndex int
	Entry, Attach            int
}

type ClassField struct {
	Name, Type           string
	Pointer, Clone       string
	Index, Address, Copy int
}

type ClassGroup struct {
	Field, Class string
	Index, Work  int // root field and work prototype slots
}

// All visits the root and then each work in construction order.
func (p *ClassPlan) All() iter.Seq[*Class] {
	return func(yield func(*Class) bool) {
		if p == nil || !yield(&p.Root) {
			return
		}
		for i := range p.Works {
			if !yield(&p.Works[i]) {
				return
			}
		}
	}
}

func (c Class) clone() Class {
	c.Fields = slices.Clone(c.Fields)
	return c
}

// FindClass returns a detached class descriptor by its declared name.
func (p *ClassPlan) FindClass(name string) (Class, bool) {
	for class := range p.All() {
		if class.Name == name && name != "" {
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
	if p.Root.CanClone || p.Root.MethodOnly {
		return fmt.Errorf("ixgo2: invalid root class %q", p.Root.Name)
	}
	linked := p.Root.TypeID != 0
	names := make(map[string]bool, len(p.Works)+1)
	var ids, rootSlots map[int]bool
	if linked {
		ids = make(map[int]bool, len(p.Works)+1)
		rootSlots = make(map[int]bool)
	}
	for class := range p.All() {
		if class.Name == "" || names[class.Name] || ids[class.TypeID] {
			return fmt.Errorf("ixgo2: invalid or duplicate class %q", class.Name)
		}
		names[class.Name] = true
		if !class.validLayout(linked) {
			return fmt.Errorf("ixgo2: invalid class layout %q", class.Name)
		}
		fields := make(map[string]bool, len(class.Fields))
		slots := rootSlots
		if linked {
			if class != &p.Root {
				slots = make(map[int]bool, len(class.Fields)+1)
			}
			ids[class.TypeID], slots[class.BaseIndex] = true, true
		}
		for _, f := range class.Fields {
			if f.Name == "" || fields[f.Name] || !class.validField(f, linked) || slots[f.Index] {
				return fmt.Errorf("ixgo2: invalid field %q on class %q", f.Name, class.Name)
			}
			fields[f.Name] = true
			if linked {
				slots[f.Index] = true
			}
		}
	}
	groups := make(map[string]bool, len(p.Groups))
	for _, g := range p.Groups {
		if g.Field == "" || names[g.Field] || groups[g.Field] {
			return fmt.Errorf("ixgo2: invalid class group %q", g.Field)
		}
		if !names[g.Class] || g.Class == p.Root.Name {
			return fmt.Errorf("ixgo2: group %q refers to unknown work class %q", g.Field, g.Class)
		}
		if linked {
			if g.Index < 0 || g.Index >= p.Root.Width || rootSlots[g.Index] || g.Work < 0 || g.Work >= len(p.Works) || p.Works[g.Work].Name != g.Class {
				return fmt.Errorf("ixgo2: invalid group layout %q", g.Field)
			}
			rootSlots[g.Index] = true
		}
		groups[g.Field] = true
	}
	return nil
}

func (c *Class) validLayout(linked bool) bool {
	if !linked {
		return c.TypeID == 0 && c.Attach == 0 && c.Entry == 0
	}
	return c.TypeID > 0 && c.BaseIndex >= 0 && c.BaseIndex < c.Width &&
		c.Attach > 0 && c.Entry >= 0 && (c.Entry == 0) == c.MethodOnly
}

func (c *Class) validField(f ClassField, linked bool) bool {
	if !linked {
		return f.Address == 0 && f.Copy == 0
	}
	if f.Index < 0 || f.Index >= c.Width || f.Address < 0 || f.Copy < 0 ||
		(f.Pointer == "") != (f.Address == 0) || (f.Clone == "") != (f.Copy == 0) {
		return false
	}
	if f.Address != 0 {
		return f.Copy == 0 || c.CanClone
	}
	switch f.Type {
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"float32", "float64", "bool", "string", "any":
		return f.Copy == 0
	}
	// A private copy rule names a package-qualified value type. Its
	// method is linked even though no field address is exported.
	dot := strings.LastIndexByte(f.Type, '.')
	return dot > 0 && dot+1 < len(f.Type) && f.Copy != 0 && c.CanClone
}

// Clone returns an independent metadata copy. It intentionally copies only
// immutable strings and slices, keeping program and instance views isolated.
func (p *ClassPlan) Clone() *ClassPlan {
	if p == nil {
		return nil
	}
	out := *p
	out.Root = p.Root.clone()
	out.Works = slices.Clone(p.Works)
	for i := range out.Works {
		out.Works[i] = p.Works[i].clone()
	}
	out.Groups = slices.Clone(p.Groups)
	return &out
}
