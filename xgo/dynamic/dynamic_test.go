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

func TestGroupMembership(t *testing.T) {
	var groups Groups[job]
	prototypes := map[string]*job{"Batch": {kind: "Batch"}}
	var resets, publications int
	for _, name := range []string{"Ready", "Done"} {
		groups.Declare(prototypes, name, "Batch", func([]*job) { publications++ })
	}
	apply := func(name string, jobs ...*job) {
		Replace(&groups, name, jobs, func(j *job, class string) bool {
			return j.kind == class && j != prototypes[class]
		}, func(*job) { resets++ })
	}
	a, b := &job{kind: "Batch"}, &job{kind: "Batch"}
	apply("Ready", a)
	apply("Done", b)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("one native item was attached to two groups")
			}
		}()
		apply("Done", b, a)
	}()
	if resets != 2 || publications != 2 || !slices.Equal(groups.Items("Ready"), []*job{a}) || !slices.Equal(groups.Items("Done"), []*job{b}) {
		t.Fatal("validation changed a live group")
	}
	if !groups.Contains(a) || !groups.Contains(b) {
		t.Fatal("lost membership after rejected change")
	}
	apply("Ready")
	if groups.Contains(a) || !groups.Contains(b) {
		t.Fatal("did not release exactly the removed item")
	}
	apply("Done", b, a)
	apply("Done", a, b)
	if !slices.Equal(groups.Items("Done"), []*job{a, b}) {
		t.Fatal("clearing a group must release its members for reuse")
	}
}

func TestGroupPublication(t *testing.T) {
	var groups Groups[job]
	prototypes := map[string]*job{"Batch": {}}
	a, b := new(job), new(job)
	apply := func(name string, items ...*job) {
		Replace(&groups, name, items, func(*job, string) bool { return true }, func(*job) {})
	}
	var onPublish func([]*job)
	groups.Declare(prototypes, "Ready", "Batch", func(items []*job) { onPublish(items) })
	groups.Declare(prototypes, "Done", "Batch", nil)
	onPublish = func(items []*job) { items[0] = b }
	apply("Ready", a)
	groups.Items("Ready")[0] = b
	if groups.Items("Ready")[0] != a {
		t.Fatal("a callback or caller mutated the placement")
	}
	mustFail := func(fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Error("expected a failed replacement")
			}
		}()
		fn()
	}
	for _, fail := range []func(){
		func() { panic("publish failed") },
		func() { apply("Ready") },
		func() { apply("Done", a) },
		func() { apply("Done", b) },
	} {
		onPublish = func([]*job) {
			if !groups.Contains(a) || !groups.Contains(b) {
				t.Fatal("replacement left a live item unprotected")
			}
			if groups.Items("Ready")[0] != a {
				t.Fatal("replacement visible before publication")
			}
			fail()
		}
		mustFail(func() { apply("Ready", b) })
		mustFail(func() { apply("Done", a) })
		apply("Done", b)
		apply("Done")
	}
	c := new(job)
	onPublish = func([]*job) { apply("Done", c) }
	apply("Ready", b)
	if groups.Items("Done")[0] != c || groups.Items("Ready")[0] != b {
		t.Fatal("an independent group could not publish from a callback")
	}
	// A subsequent replacement must see both committed groups.
	mustFail(func() { apply("Done", b) })
	mustFail(func() { apply("Ready", c) })
}

func TestGroupReplacementAfterPanic(t *testing.T) {
	var groups Groups[job]
	classes := map[string]*job{"Batch": {}}
	a, b, c, d := new(job), new(job), new(job), new(job)
	var published []*job
	groups.Declare(classes, "Ready", "Batch", func(items []*job) { published = items })
	groups.Declare(classes, "Done", "Batch", nil)
	valid := func(*job, string) bool { return true }
	apply := func(name string, items ...*job) {
		Replace(&groups, name, items, valid, func(*job) {})
	}
	apply("Ready", a, b)
	original, snapshot := published, groups.Items("Ready")
	func() {
		defer func() {
			if err := recover(); err != "reset failed" {
				t.Fatalf("expected a failed reset, got %v", err)
			}
		}()
		Replace(&groups, "Ready", []*job{b, c}, valid, func(j *job) {
			if j == c {
				apply("Done", d)
				panic("reset failed")
			}
		})
	}()
	if !slices.Equal(groups.Items("Ready"), []*job{a, b}) || !slices.Equal(groups.Items("Done"), []*job{d}) {
		t.Fatal("rollback crossed the group boundary")
	}
	if groups.Contains(c) || !groups.Contains(d) {
		t.Fatal("rollback did not preserve the nested membership")
	}
	apply("Done", d, c)
	apply("Ready")
	apply("Done", b, a)
	if !slices.Equal(original, []*job{a, b}) || !slices.Equal(snapshot, original) {
		t.Fatal("reusing storage changed an earlier snapshot")
	}
}

// Change one member on each iteration and hold the other groups live.
func BenchmarkReplaceGroup(b *testing.B) {
	for _, size := range []int{0, 1, 8, 64, 1024} {
		for _, count := range []int{1, 8} {
			name := "items=" + strconv.Itoa(size) + "/groups=" + strconv.Itoa(count)
			b.Run(name, func(b *testing.B) {
				var groups Groups[job]
				classes := map[string]*job{"Job": {}}
				valid := func(w *job, class string) bool { return w.kind == class }
				reset := func(w *job) { w.data = nil }
				publish := Publisher[job](func(n int, at func(int) any) {
					for i := range n {
						if at(i) == nil {
							b.Fatal(i)
						}
					}
				})
				var items []any
				for i := range count {
					key := strconv.Itoa(i)
					groups.Declare(classes, key, "Job", publish)
					items = make([]any, size+1)
					for j := range items {
						items[j] = &job{kind: "Job"}
					}
					Replace(&groups, key, items[:size], valid, reset)
				}
				target := strconv.Itoa(count - 1)
				start := 0
				b.ReportAllocs()
				for b.Loop() {
					start ^= 1
					Replace(&groups, target, items[start:start+size], valid, reset)
				}
			})
		}
	}
}
