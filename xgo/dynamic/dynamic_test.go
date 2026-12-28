package dynamic

import (
	"slices"
	"strconv"
	"testing"
)

type job struct {
	kind string
	data Instance
}

func TestInstances(t *testing.T) {
	var attach func(*job, int)
	attach = func(j *job, n int) {
		j.data = NewInstance(j, func() { n++ }, func(target any) { attach(target.(*job), n) }, "n", &n)
	}
	source := new(job)
	attach(source, 5)
	value := func(j *job, name string) any { return FieldPtr(j.data, name) }
	Run(nil)
	Run(source.data)
	child, descendant := new(job), new(job)
	for _, pair := range [][2]*job{{source, child}, {child, descendant}} {
		if !pair[0].data.Fork(pair[1]) {
			t.Fatal("failed to fork a custom instance")
		}
		Run(pair[1].data)
	}
	for i, j := range []*job{source, child, descendant} {
		n := value(j, "n").(*int)
		if Self(j.data) != j || *n != 6+i {
			t.Fatal("expected a fresh instance inheriting from the immediate parent")
		}
	}
	if value(new(job), "n") != nil || value(child, "missing") != nil || Self(nil) != nil {
		t.Fatal("unexpected data for missing field or instance")
	}
}

func TestFields(t *testing.T) {
	for _, n := range []int{4, 20} {
		var first, last int
		args := []any{"duplicate", &first, "nil", (*int)(nil), "invalid", 17, "duplicate", &last}
		for i := 4; i < n; i++ {
			args = append(args, strconv.Itoa(i), new(int))
		}
		inst := NewInstance(nil, nil, nil, args...)
		clear(args)
		get := func(name string) any { return FieldPtr(inst, name) }
		if get("duplicate") != &last || get("nil") != nil || get("invalid") != nil {
			t.Fatalf("invalid field table of size %d", n)
		}
	}
}

func TestGroupReplacement(t *testing.T) {
	var groups Groups[job]
	classes := map[string]*job{"Batch": {kind: "Batch"}}
	var published []*job
	groups.Declare(classes, "Row", "Batch", Publisher[job](func(n int, at func(int) any) {
		published = make([]*job, n)
		for i := range published {
			published[i] = at(i).(*job)
		}
	}))
	apply := func(items ...any) {
		Replace(&groups, "Row", items, func(j *job, class string) bool { return j.kind == class && classes[class] != j }, func(j *job) { j.data = nil })
	}
	data := NewInstance(nil, nil, nil)
	a, b := &job{"Batch", data}, &job{"Batch", data}
	apply(b, a)
	if groups.Class("Row") != "Batch" || !slices.Equal(published, []*job{b, a}) ||
		!slices.Equal(groups.Items("Row"), published) || a.data != nil || b.data != nil {
		t.Fatal("incorrect group initialization")
	}
	a.data = data
	for _, bad := range []any{nil, (*job)(nil), classes["Batch"], new(job), "bad", a} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted invalid item %v", bad)
				}
			}()
			apply(a, bad)
		}()
		if a.data != data || !slices.Equal(published, []*job{b, a}) || !slices.Equal(groups.Items("Row"), published) {
			t.Fatal("group changed before all items were validated")
		}
	}
	apply()
	if len(groups.Items("Row")) != 0 || len(published) != 0 {
		t.Fatal("empty group was not published")
	}
}
