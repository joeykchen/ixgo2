package engine

import (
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
			model := ClassModel{New: func(...string) any { t.Fatal("native factory saw an invalid project"); return nil }, Lookup: func(any, string) any { return nil }, Register: func(any, host.ClassInstance) {}}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted mismatched class receiver")
				}
			}()
			i.ClassRuntime().Mount(model, tc.root, []any{tc.work})
		})
	}
}

func TestClassRuntimePlanIsDetached(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Stage", TypeID: 1, Width: 1}}
	p := newProgram(Code{Classes: plan})
	i := &Instance{program: p}
	if got := (&Instance{program: newProgram(Code{})}).ClassRuntime().Plan(); got != nil {
		t.Fatal("ordinary program exposed a class runtime plan")
	}
	runtime := i.ClassRuntime()
	copy := runtime.Plan()
	if copy == nil || copy == plan || copy.Root.Name != "Stage" {
		t.Fatalf("unexpected runtime plan %#v", copy)
	}
	copy.Root.Name = "changed"
	if runtime.Plan().Root.Name != "Stage" || p.Classes().Root.Name != "Stage" {
		t.Fatal("class runtime plan was not detached")
	}
}

func TestClassMethodValidation(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Stage", TypeID: 1, Width: 2, Entry: 1, Attach: 2}}
	code := Code{Classes: plan, Funcs: []*Function{
		{FunctionCode: FunctionCode{Params: []Kind{PointerKind}}},
		{FunctionCode: FunctionCode{Params: []Kind{PointerKind, AnyKind}}},
	}}
	if err := code.ValidateClasses(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int{0, -1, 2, 3} {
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
