package engine

import (
	"go/token"
	"slices"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/host"
)

func TestClassMountRejectsForeignObjectsBeforeConstructing(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Stage", TypeID: 1, Width: 1}, Works: []bytecode.Class{{Name: "Item", TypeID: 2, Width: 1}}}
	code := newProgram(Code{Classes: plan})
	i := &Instance{program: code}
	other := &Instance{program: code}
	receiver := func(owner *Instance, id int) *scriptBox {
		return &scriptBox{owner: owner, typ: &DynamicType{Kind: PointerKind, ID: id}, value: Slot{X: &Slot{X: make(Fields, 1)}}}
	}
	for _, tc := range []struct {
		name       string
		root, work *scriptBox
	}{
		{"root", receiver(other, 1), receiver(i, 2)},
		{"work", receiver(i, 1), receiver(other, 2)},
		{"swapped", receiver(i, 2), receiver(i, 1)},
		{"wrong prototype", receiver(i, 1), receiver(i, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := host.ClassModel{New: func(...string) any { t.Fatal("native factory saw an invalid project"); return nil }, Lookup: func(any, string) any { return nil }, Register: func(any, host.ClassInstance) {}}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted mismatched class receiver")
				}
			}()
			i.ClassRuntime().Mount(model, tc.root, []any{tc.work})
		})
	}
}

func TestClassMethodValidation(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Stage", TypeID: 1, Width: 2, Entry: 1, Attach: 2}}
	code := Code{Classes: plan, Funcs: []*Function{
		{FunctionCode: FunctionCode{Params: []Kind{PointerKind}}},
		{FunctionCode: FunctionCode{Params: []Kind{PointerKind, AnyKind}}},
		{FunctionCode: FunctionCode{Params: []Kind{PointerKind}, Captures: []Capture{{}}}},
	}}
	if err := code.ValidateClasses(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int{0, -1, 2, 3, 4} {
		plan.Root.Entry = bad
		if code.ValidateClasses() == nil {
			t.Errorf("accepted entry %d", bad)
		}
	}
	plan.Root.Entry = 1
	plan.Root.Fields = []bytecode.ClassField{{Name: "Score", Type: "Counter", Index: 1, Pointer: "Address", Address: 1}}
	if code.ValidateClasses() == nil {
		t.Fatal("accepted address method without result")
	}
}

// Exercise both the inline scan and the shared index across instances.
func TestLinkedClassFields(t *testing.T) {
	for _, size := range []int{0, 1, 7, 8, 32} {
		plan := &bytecode.ClassPlan{Root: bytecode.Class{TypeID: 1, Fields: make([]bytecode.ClassField, size)}}
		layout := &plan.Root
		for j := range layout.Fields {
			layout.Fields[j].Name = strconv.Itoa(j)
		}
		p := newProgram(Code{Classes: plan})
		for range 2 {
			obj := &classInstance{layout: &p.classes[0], fields: make([]any, size)}
			for j, f := range layout.Fields {
				obj.fields[j] = &j
				if obj.FieldPtr(f.Name) != &j {
					t.Fatal("incorrect address", size, f.Name)
				}
			}
			if obj.FieldPtr("unknown") != nil {
				t.Fatal("unexpected field", size)
			}
		}
	}
}

func TestLinkedClassCopyRules(t *testing.T) {
	for _, n := range []int{0, 1, 7, 8, 32} {
		work := bytecode.Class{Name: "Job", TypeID: 2, CanClone: true}
		work.Fields = append(work.Fields, bytecode.ClassField{Name: "private", Copy: 1})
		for j := range n {
			work.Fields = append(work.Fields, bytecode.ClassField{Name: strconv.Itoa(j), Address: 2, Copy: 3})
		}
		code := Code{Classes: &bytecode.ClassPlan{Root: bytecode.Class{TypeID: 1}, Works: []bytecode.Class{work}}}
		layout := code.linkClasses()[1]
		if len(layout.live) != n || len(layout.copies) != n+1 || layout.copies[0].Name != "private" {
			t.Fatalf("fields = %d, copies = %d", len(layout.live), len(layout.copies))
		}
		obj := &classInstance{layout: &layout, fields: make([]any, n)}
		for j := range n {
			obj.fields[j] = &j
			if obj.FieldPtr(strconv.Itoa(j)) != &j {
				t.Fatalf("address shifted by a private field at index %d", j)
			}
		}
		if obj.FieldPtr("private") != nil {
			t.Fatal("a copy rule exposed a field")
		}
	}
}

// Only distinct copy receivers containing arrays need stored layouts.
// The image must survive the function renumbering done by entry selection.
func TestClassGroupLayouts(t *testing.T) {
	plan := &bytecode.ClassPlan{
		Root:   bytecode.Class{TypeID: 1},
		Works:  []bytecode.Class{{Fields: []bytecode.ClassField{{Copy: 8}, {Copy: 6}, {Copy: 8}}}},
		Groups: []bytecode.ClassGroup{{Work: 0}, {Work: 0}},
	}
	code := Code{Files: token.NewFileSet(), Classes: plan}
	code.AddGroupZero(6, Slot{X: Fields{{}}})
	snapshot := func(rewrite bool) *ProgramImage {
		s, err := Snapshot(newProgram(code), rewrite)
		if err != nil {
			t.Fatal(err)
		}
		return &s.ProgramImage
	}
	view := snapshot(false)
	if view.Classes != plan {
		t.Fatal("read-only snapshot copied the class plan")
	}
	if view.GroupShapes != nil {
		t.Fatal("ordinary copy stored a group layout")
	}
	code.AddGroupZero(8, Slot{X: []int{0, 0}})
	img := snapshot(true)
	if len(img.GroupShapes) != 2 || img.GroupShapes[1] != nil {
		t.Fatal("repeated or unnecessary layout")
	}
	fields := img.Classes.Works[0].Fields
	fields[0].Copy, fields[2].Copy = 2, 2
	if plan.Works[0].Fields[0].Copy != 8 {
		t.Fatal("renumbering the snapshot changed the program's class plan")
	}
	z, err := img.restoreGroupZeros()
	ints, _ := z[2].([]int)
	if err != nil || len(z) != 1 || !slices.Equal(ints, []int{0, 0}) {
		t.Fatalf("restored layouts %v: %v", z, err)
	}
	for _, bad := range [][]ImageRecord{
		img.GroupShapes[:1],
		{{{Width: 2}}, nil},
		{{{Width: 1}}, nil},
		{{{Width: -1}}, nil},
	} {
		img.GroupShapes = bad
		if _, err := img.restoreGroupZeros(); err == nil {
			t.Errorf("accepted invalid group layouts %v", bad)
		}
	}
}
