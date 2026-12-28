package compiler

import (
	"fmt"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

// Resolve the exact receiver methods before dead-code elimination. Class
// entry points do not expose the rest of the receiver's method set.
func (c *compiler) linkClasses(pkg *types.Package, plan *bytecode.ClassPlan) error {
	if err := plan.Validate(); err != nil {
		return err
	}
	c.p.Classes = plan
	var grouped map[string]int
	if len(plan.Groups) != 0 {
		works := make(map[string]int, len(plan.Works))
		grouped = make(map[string]int, len(plan.Groups))
		for j := range plan.Works {
			works[plan.Works[j].Name] = j
		}
		for j := range plan.Groups {
			g := &plan.Groups[j]
			g.Work = works[g.Class]
			grouped[g.Class] = g.Work
		}
	}
	for class := range plan.All() {
		name, ok := pkg.Scope().Lookup(class.Name).(*types.TypeName)
		if !ok {
			return fmt.Errorf("ixgo2: missing class %q", class.Name)
		}
		typ := name.Type()
		if named, ok := types.Unalias(typ).(*types.Named); !ok || named.TypeParams().Len() > named.TypeArgs().Len() {
			return fmt.Errorf("ixgo2: class %s requires a concrete type", class.Name)
		}
		record, ok := typ.Underlying().(*types.Struct)
		if !ok {
			return fmt.Errorf("ixgo2: class %s is not a struct", class.Name)
		}
		class.TypeID = c.typeID(types.NewPointer(typ))
		class.Width = record.NumFields()
		field := func(key string) (int, types.Type) {
			for j := range record.NumFields() {
				if f := record.Field(j); f.Name() == key {
					return j, f.Type()
				}
			}
			c.fail(name.Pos(), "class %s has no field %s", class.Name, key)
			return 0, nil
		}
		idx, base := field(class.Base)
		class.BaseIndex = idx
		class.Attach = c.classMethod(base, "XgoAttach")
		if class == &plan.Root {
			class.Entry = c.classMethod(typ, "MainEntry")
			for j := range plan.Groups {
				g := &plan.Groups[j]
				slot, t := field(g.Field)
				work := pkg.Scope().Lookup(g.Class)
				if work == nil || !types.Identical(t, types.NewSlice(types.NewPointer(work.Type()))) {
					return fmt.Errorf("ixgo2: invalid group %s.%s", class.Name, g.Field)
				}
				g.Index = slot
			}
		} else if !class.MethodOnly {
			class.Entry = c.classMethod(typ, "Main")
		}
		for j := range class.Fields {
			f := &class.Fields[j]
			index, t := field(f.Name)
			f.Index = index
			if f.Pointer != "" {
				f.Address = c.classMethod(t, f.Pointer)
			} else if f.Clone == "" {
				if scalar := types.Universe.Lookup(f.Type); scalar == nil || !types.Identical(t.Underlying(), scalar.Type().Underlying()) {
					return fmt.Errorf("ixgo2: invalid scalar field %s.%s", class.Name, f.Name)
				}
			}
			if f.Clone != "" {
				f.Copy = c.classMethod(t, f.Clone)
				if j, ok := grouped[class.Name]; ok && containsArray(t) {
					if c.p.GroupShapes == nil {
						c.p.GroupShapes = make([]*engine.RecordShape, len(plan.Works))
					}
					c.p.GroupShapes[j] = c.recordShape(record, name.Pos())
				}
			}
		}
	}
	return plan.Validate()
}

// Pointers and slices are references. Only inline array storage can
// have non-nil backing at its zero value.
func containsArray(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Array:
		return true
	case *types.Struct:
		for i := range u.NumFields() {
			if containsArray(u.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}

func (c *compiler) classMethod(typ types.Type, name string) int {
	ptr := types.NewPointer(typ)
	obj, _, _ := types.LookupFieldOrMethod(ptr, false, nil, name)
	if fn, ok := obj.(*types.Func); ok && types.Identical(ptr, fn.Signature().Recv().Type()) {
		if id, ok := c.scriptFunction(fn); ok {
			return int(id) + 1
		}
	}
	set := types.NewMethodSet(ptr)
	sel := set.Lookup(nil, name)
	if sel == nil {
		c.fail(0, "missing class method (*%s).%s", typ, name)
	}
	return int(c.methodTarget(sel, sel.Obj().(*types.Func), nil)) + 1
}
