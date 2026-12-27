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
	runtime, err := i.InstallClasses(ClassModel{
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

func TestInstallClassModel(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Project"}}
	i := &Instance{program: newProgram(Code{Classes: plan})}
	called := false
	r, err := i.InstallClassModel(ClassModel{
		New: func(bytecode.Class) any { called = true; return "ok" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.New("Project"); err != nil || got != "ok" || !called {
		t.Fatalf("model install = %v, %v, called=%v", got, err, called)
	}
	if _, err := r.Field(nil, "value"); err == nil {
		t.Fatal("missing field callback accepted")
	}
}

func TestInstalledClassSnapshot(t *testing.T) {
	plan := &bytecode.ClassPlan{
		Root:  bytecode.Class{Name: "Project", Fields: []bytecode.ClassField{{Name: "title"}}},
		Works: []bytecode.Class{{Name: "Sprite", Fields: []bytecode.ClassField{{Name: "score"}}}},
	}
	p := newProgram(Code{})
	p.SetClasses(plan)
	i := &Instance{program: p}
	r, err := i.InstallClasses(ClassModel{New: func(class bytecode.Class) any {
		name := class.Fields[0].Name
		class.Fields[0].Name = "changed by host"
		return name
	}})
	if err != nil {
		t.Fatal(err)
	}
	// A later publication and edits to either public view must not alter
	// the metadata used by an already installed runtime.
	plan.Root.Fields[0].Name = "new title"
	p.SetClasses(plan)
	r.Plan().Works[0].Fields[0].Name = "changed by caller"
	for range 2 {
		for class, want := range map[string]string{"Project": "title", "Sprite": "score"} {
			if got, err := r.New(class); err != nil || got != want {
				t.Errorf("%s field = %v, want %s, err %v", class, got, want, err)
			}
		}
	}
}

func TestClassRuntimeNewRootCopiesWorkNames(t *testing.T) {
	plan := &bytecode.ClassPlan{Root: bytecode.Class{Name: "Project"}}
	i := &Instance{program: newProgram(Code{Classes: plan})}
	var got []string
	r, err := i.InstallClasses(ClassModel{
		NewRoot: func(class bytecode.Class, works []string) any {
			if class.Name != "Project" {
				t.Fatalf("root class = %q", class.Name)
			}
			got = works
			return "root"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	works := []string{"Ball", "Pen"}
	value, err := r.NewRoot(works...)
	if err != nil || value != "root" {
		t.Fatalf("new root = %v, %v", value, err)
	}
	works[0] = "changed"
	if got[0] != "Ball" {
		t.Fatalf("work names were not detached: %v", got)
	}
}
