package host

import (
	"reflect"
	"slices"
	"testing"

	"example.org/host/core"
	"example.org/host/planner"
)

type Native struct {
	planner.TaskBase
	Owner *Registry
	Value int
}

func (*Native) Main() {}

type Registry struct {
	Native   *Native
	Manual   planner.Task
	Value    Native
	Cache    *Native
	hidden   *Native
	Group    []Native
	Pointers []*Native
	Invalid  []string
}

func TestNativeClassSet(t *testing.T) {
	var empty *Native
	m := core.NewClassSet([]planner.Task{empty, empty})
	if m.Err != nil {
		t.Fatal(m.Err)
	}
	for _, name := range []string{"Manual", "Value", "hidden"} {
		m.Types[name] = reflect.TypeFor[Native]()
	}
	old := &Native{Value: 41}
	r := Registry{Native: old, Cache: old, hidden: old}
	root := reflect.ValueOf(&r).Elem()
	if _, err := m.Preview(reflect.ValueOf(r)); err == nil {
		t.Fatal("accepted unaddressable project")
	}
	preview, err := m.Preview(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name, obj := range m.Fields(preview) {
		names = append(names, name)
		target, err := m.ResolveObject(preview, name)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := m.Object(preview, target); !ok || got != obj || got == old {
			t.Fatal("incorrect preview object", name)
		}
	}
	if !slices.Equal(names, []string{"Native", "Manual", "Value"}) || r.Native != old || r.Manual != nil || r.Cache != old {
		t.Fatal("preview changed live storage or exposed a private field", names)
	}
	if _, err := m.ResolveObject(preview, "hidden"); err == nil {
		t.Fatal("resolved a private field without an access policy")
	}
	for _, name := range []string{"Missing", "Invalid", "Manual"} {
		if _, err := m.ResolveGroup(preview, name); err == nil {
			t.Fatal("accepted invalid group", name)
		}
	}
	for _, name := range []string{"Group", "Pointers"} {
		group, err := m.ResolveGroup(preview, name)
		if err != nil {
			t.Fatal(err)
		}
		items := m.AppendGroup(root, group, nil, 2, func(v reflect.Value, i int) planner.Task {
			obj := v.Addr().Interface().(*Native)
			m.BindOwner(obj, root, 0, 1)
			obj.Value = i + 1
			return obj
		})
		for i, item := range items {
			obj := item.(*Native)
			if obj.Value != i+1 || obj.Owner != &r || name == "Group" && obj != &r.Group[i] || name == "Pointers" && obj != r.Pointers[i] {
				t.Fatal("group did not initialize in its final storage", name)
			}
		}
		m.AppendGroup(root, group, nil, 0, nil)
	}
	if r.Group == nil || r.Pointers == nil || len(r.Group)+len(r.Pointers) != 0 {
		t.Fatal("empty groups retained stale pointers")
	}
}
