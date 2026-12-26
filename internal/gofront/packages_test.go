package gofront

import (
	"errors"
	"go/token"
	"maps"
	"slices"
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
		reached := make(map[string]bool)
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
		if len(g["a"].deps) != 2 || len(seen) != 4 || !maps.Equal(seen, reached) {
			t.Fatalf("duplicate or unreachable imports: %v, %v", g["a"].deps, seen)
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

func TestVisitStopsAtFirstError(t *testing.T) {
	halt := errors.New("compile error")
	g := Graph[int]{"a": {Path: "a"}, "b": {Path: "b", deps: []string{"b"}}}
	if err := g.Visit(func(*Package[int]) error { return halt }); err != halt {
		t.Fatalf("got %v, want %v", err, halt)
	}
}
