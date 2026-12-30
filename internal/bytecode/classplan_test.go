package bytecode

import "testing"

func TestClassPlanLookupAndValidation(t *testing.T) {
	plan := &ClassPlan{
		Root:   Class{Name: "Project"},
		Works:  []Class{{Name: "Sprite", Fields: []ClassField{{Name: "score"}, {Name: "lives"}}}},
		Groups: []ClassGroup{{Field: "Sprites", Class: "Sprite"}},
	}
	if got, ok := plan.FindClass("Sprite"); !ok || got.Fields[0].Name != "score" {
		t.Fatalf("class lookup = %#v, %v", got, ok)
	}
	if got, ok := plan.FindGroup("Sprites"); !ok || got.Class != "Sprite" {
		t.Fatalf("group lookup = %#v, %v", got, ok)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	plan.Groups[0].Class = "Missing"
	if err := plan.Validate(); err == nil {
		t.Fatal("accepted a group with an unknown class")
	}
}

func TestRejectInvalidClassPlans(t *testing.T) {
	plan := ClassPlan{Root: Class{Name: "Stage", Fields: []ClassField{{Name: "Score"}}}, Works: []Class{{Name: "Item"}}, Groups: []ClassGroup{{Field: "Row", Class: "Item"}}}
	for name, corrupt := range map[string]func(*ClassPlan){
		"empty root field":     func(p *ClassPlan) { p.Root.Fields[0].Name = "" },
		"duplicate root field": func(p *ClassPlan) { p.Root.Fields = append(p.Root.Fields, p.Root.Fields[0]) },
		"duplicate work":       func(p *ClassPlan) { p.Works = append(p.Works, p.Works[0]) },
		"duplicate group":      func(p *ClassPlan) { p.Groups = append(p.Groups, p.Groups[0]) },
		"root group":           func(p *ClassPlan) { p.Groups[0].Class = "Stage" },
		"group shadows work":   func(p *ClassPlan) { p.Groups[0].Field = "Item" },
		"root clone":           func(p *ClassPlan) { p.Root.CanClone = true },
	} {
		p := plan.Clone()
		corrupt(p)
		if err := p.Validate(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestClassPlanLinkedSlots(t *testing.T) {
	plan := ClassPlan{
		Root: Class{Name: "Stage", TypeID: 1, Width: 4, Attach: 1, Entry: 2,
			Fields: []ClassField{{Name: "Score", Type: "int", Index: 1}, {Name: "Title", Type: "string", Index: 2}}},
		Works: []Class{{Name: "Item", TypeID: 2, Width: 4, Attach: 3, MethodOnly: true,
			Fields: []ClassField{{Name: "Score", Type: "int", Index: 1}, {Name: "Count", Type: "int", Index: 3}}}},
		Groups: []ClassGroup{{Field: "Items", Class: "Item", Index: 3}},
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, breakPlan := range map[string]func(*ClassPlan){
		"base alias":         func(p *ClassPlan) { p.Root.Fields[0].Index = 0 },
		"field alias":        func(p *ClassPlan) { p.Root.Fields[1].Index = 1 },
		"work base alias":    func(p *ClassPlan) { p.Works[0].Fields[0].Index = 0 },
		"work field alias":   func(p *ClassPlan) { p.Works[0].Fields[1].Index = 1 },
		"group alias":        func(p *ClassPlan) { p.Groups[0].Index = 2 },
		"group slot alias":   func(p *ClassPlan) { p.Groups = append(p.Groups, ClassGroup{Field: "More", Class: "Item", Index: 3}) },
		"prototype":          func(p *ClassPlan) { p.Groups[0].Work = 1 },
		"unsupported scalar": func(p *ClassPlan) { p.Root.Fields[0].Type = "complex64" },
		"copy scalar":        func(p *ClassPlan) { p.Root.Fields[0].Clone = "Copy"; p.Root.Fields[0].Copy = 1 },
		"missing address":    func(p *ClassPlan) { p.Root.Fields[0].Pointer = "Ptr" },
		"method only":        func(p *ClassPlan) { p.Works[0].Entry = 1 },
		"duplicate id":       func(p *ClassPlan) { p.Works[0].TypeID = 1 },
		"no type":            func(p *ClassPlan) { p.Root.TypeID = 0 },
	} {
		p := plan.Clone()
		breakPlan(p)
		if err := p.Validate(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestClassPlanPrivateCopy(t *testing.T) {
	field := ClassField{Name: "Count", Type: "example.org/jobs.Counter", Index: 1, Clone: "Copy", Copy: 4}
	plan := ClassPlan{
		Root:  Class{Name: "Plan", TypeID: 1, Width: 1, Attach: 1, Entry: 2},
		Works: []Class{{Name: "Job", TypeID: 2, Width: 2, Attach: 3, MethodOnly: true, CanClone: true, Fields: []ClassField{field}}},
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Class){
		"no clone":     func(c *Class) { c.CanClone = false },
		"scalar":       func(c *Class) { c.Fields[0].Type = "int" },
		"other basic":  func(c *Class) { c.Fields[0].Type = "int64" },
		"no package":   func(c *Class) { c.Fields[0].Type = ".Counter" },
		"no type name": func(c *Class) { c.Fields[0].Type = "example.org/jobs." },
		"missing type": func(c *Class) { c.Fields[0].Type = "" },
		"missing name": func(c *Class) { c.Fields[0].Clone = "" },
		"missing link": func(c *Class) { c.Fields[0].Copy = 0 },
	} {
		p := plan.Clone()
		change(&p.Works[0])
		if err := p.Validate(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
