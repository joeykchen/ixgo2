package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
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
			model := ClassModel{New: func(...string) any { t.Fatal("native factory saw an invalid project"); return nil }, Lookup: func(any, string) any { return nil }, Register: func(any, any, func(), func(any), ...any) {}}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted mismatched class receiver")
				}
			}()
			model.Mount(CallFrame{instance: i, regs: []Slot{{X: tc.root}, {X: []any{tc.work}}}, site: HostCallSite{ArgCount: 2, Second: 1}})
		})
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
