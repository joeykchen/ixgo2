package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

func TestClassRuntimeOperations(t *testing.T) {
	plan := &bytecode.ClassPlan{
		Root:   bytecode.Class{Name: "Project"},
		Works:  []bytecode.Class{{Name: "Sprite", CanClone: true}},
		Groups: []bytecode.ClassGroup{{Field: "Sprites", Class: "Sprite"}},
	}
	i := &Instance{program: newProgram(Code{Classes: plan})}
	var attached, cloned, grouped int
	runtime, err := i.InstallClasses(ClassBindings{
		New: func(class bytecode.Class) any { return class.Name },
		Attach: func(class bytecode.Class, script, native any, isClone bool) {
			if class.Name != "Sprite" || script != "script" || native != "native" || isClone {
				t.Errorf("attach arguments = %q, %v, %v, %v", class.Name, script, native, isClone)
			}
			attached++
		},
		Clone: func(class bytecode.Class, target, source any) { cloned++ },
		Group: func(group bytecode.ClassGroup, values []any) {
			if group.Field != "Sprites" || len(values) != 2 {
				t.Errorf("group = %#v, values = %#v", group, values)
			}
			grouped++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if i.ClassesRuntime() != runtime {
		t.Fatal("instance did not retain class runtime")
	}
	if got, err := runtime.New("Sprite"); err != nil || got != "Sprite" {
		t.Fatalf("new = %v, %v", got, err)
	}
	if err := runtime.Attach("Sprite", "script", "native", false); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Clone("Sprite", "target", "source"); err != nil {
		t.Fatal(err)
	}
	if err := runtime.ReplaceGroup("Sprites", []any{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if attached != 1 || cloned != 1 || grouped != 1 {
		t.Fatalf("operations = %d, %d, %d", attached, cloned, grouped)
	}
	if _, err := runtime.New("Missing"); err == nil {
		t.Fatal("unknown class accepted")
	}
}
