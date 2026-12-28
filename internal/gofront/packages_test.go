package gofront

import (
	"errors"
	"go/token"
	"slices"
	"strconv"
	"testing"
)

func TestGraph(t *testing.T) {
	fs := token.NewFileSet()
	files, err := ParseFiles(fs, "", map[string]string{"main.go": `package main;import (_ "z"; _ "a")`})
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{
		"a": `package a;import _ "native"`,
		"z": `package z;import _ "native"`,
		"b": `package b`,
	}
	for _, cycle := range []bool{false, true} {
		seen := map[string]bool{}
		extra := map[string][]string{
			"":            {"a", "z"},
			"a":           {"native"},
			"unreachable": {"missing"},
		}
		if cycle {
			extra["b"] = []string{"a"}
		}
		reached := make(Imports)
		g, err := Resolve(files, extra, reached, func(path string) (*Package[struct{}], error) {
			if seen[path] {
				t.Fatalf("duplicate load of %q", path)
			}
			seen[path] = true
			if path == "native" {
				return nil, nil
			}
			u, err := Parse[struct{}](fs, path, map[string]string{"file.go": sources[path]}, false)
			if err == nil && path == "a" {
				err = u.AddPatch(fs, map[string]string{"patch.go": `package a;import (_ "a"; _ "b")`})
			}
			return u, err
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(g["a"].deps) != 2 || len(seen) != 4 || len(reached) != len(seen) {
			t.Fatalf("duplicate or unreachable imports: %v, %v", g["a"].deps, seen)
		}
		for path := range seen {
			if !reached.Has(path) {
				t.Fatalf("missing import %q", path)
			}
		}
		var order []string
		err = g.Visit(func(u *Package[struct{}]) error { order = append(order, u.Path); return nil })
		if cycle {
			if err == nil || err.Error() != "import cycle among [a b]" || !slices.Equal(order, []string{"z"}) {
				t.Fatalf("cycle: %v, %v", order, err)
			}
		} else if err != nil || !slices.Equal(order, []string{"b", "a", "z"}) {
			t.Fatalf("initialization order: %v, %v", order, err)
		}
	}
}

func TestImportEdges(t *testing.T) {
	fs := token.NewFileSet()
	files, err := ParseFiles(fs, "", map[string]string{"main.go": `package main; import _ "app"`})
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"a", "new", "z", "new"}} {
		var loaded []string
		g, err := Resolve(files, map[string][]string{"app": extra}, Imports{}, func(name string) (*Package[int], error) {
			loaded = append(loaded, name)
			if name != "app" {
				return &Package[int]{Path: name}, nil
			}
			p, err := Parse[int](fs, name, map[string]string{
				"first.go":  `package app; import (_ "z"; _ "a")`,
				"second.go": `package app; import (_ "a"; _ "z")`,
			}, false)
			if err == nil {
				err = p.AddPatch(fs, map[string]string{"patch.go": `package app; import (_ "app"; _ "b"; _ "a")`})
			}
			return p, err
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"app", "z", "a", "b"}
		if len(extra) > 0 {
			want = append(want, "new")
		}
		if !slices.Equal(loaded, want) || !slices.Equal(g["app"].deps, want[1:]) {
			t.Fatalf("loads %v, dependencies %v, want %v", loaded, g["app"].deps, want)
		}
	}
}

func TestSharedImports(t *testing.T) {
	extra := map[string][]string{
		"":  {"b", "a", "b"},
		"b": {"z", "c", "z"},
		"a": {"z", "c", "z"},
		"c": {"z"},
	}
	var loaded, ready []string
	g, err := Resolve(nil, extra, Imports{}, func(name string) (*Package[int], error) {
		loaded = append(loaded, name)
		return &Package[int]{Path: name}, nil
	})
	if err != nil || !slices.Equal(loaded, []string{"b", "a", "z", "c"}) {
		t.Fatal("loader order", loaded, err)
	}
	for _, name := range []string{"a", "b"} {
		if !slices.Equal(g[name].deps, []string{"z", "c"}) || !slices.Equal(extra[name], []string{"z", "c", "z"}) {
			t.Fatalf("%s: edges %v, input %v", name, g[name].deps, extra[name])
		}
	}
	err = g.Visit(func(u *Package[int]) error {
		ready = append(ready, u.Path)
		return nil
	})
	if err != nil || !slices.Equal(ready, []string{"z", "c", "a", "b"}) {
		t.Fatal("initialization order", ready, err)
	}
}

func BenchmarkSharedImports(b *testing.B) {
	const parents, shared = 192, 32
	extra := map[string][]string{}
	for i := range parents {
		name := "p" + strconv.Itoa(i)
		extra[""] = append(extra[""], name)
		for j := range shared {
			extra[name] = append(extra[name], "s"+strconv.Itoa(j))
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		g, err := Resolve(nil, extra, Imports{}, func(name string) (*Package[int], error) {
			return &Package[int]{Path: name}, nil
		})
		if err != nil || len(g) != parents+shared {
			b.Fatal(len(g), err)
		}
	}
}

func TestVisitStopsAtFirstError(t *testing.T) {
	halt := errors.New("compile error")
	g := Graph[int]{"a": {Path: "a"}, "b": {Path: "b", deps: []string{"b"}}}
	if err := g.Visit(func(*Package[int]) error { return halt }); err != halt {
		t.Fatalf("got %v, want %v", err, halt)
	}
}
