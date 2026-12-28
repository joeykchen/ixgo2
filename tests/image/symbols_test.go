package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageConstantRequirements(t *testing.T) {
	for _, tc := range []struct {
		src          string
		expose, want bool
	}{
		{"const N=42; func F() int { return N }", false, false},
		{"func F() int { return 42 }", true, false},
		{"const N=1.0/3", true, true},
	} {
		p, err := (compiler.Options{ExposeMethods: tc.expose}).CompileFiles(map[string]string{"main.go": "package main; " + tc.src}, nil)
		if err != nil {
			t.Fatal(err)
		}
		req, err := image.Inspect(ixgotest.Marshal(t, p))
		if err != nil || req.ExactConstants != tc.want || req.ScriptReflection {
			t.Errorf("%s: requirements = %+v, %v", tc.src, req, err)
		}
	}
}

func TestImageConstants(t *testing.T) {
	p := ixgotest.CompileMethods(t, `const (
 Yes=true
 No=false
 Message="a\n\x00\xff"
 Large=-(1<<200)
 Integer=2
 Float=2.0
 Typed float64=-2
 Fraction=1.0/3
 Huge=1e10000
 Z=2-3i
 Mixed=1.0/3+0.5i
 )`)
	q := ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p))
	for _, name := range []string{"Yes", "No", "Message", "Large", "Integer", "Float", "Typed", "Fraction", "Huge", "Z", "Mixed"} {
		sym, ok := q.GetSymbol("main." + name)
		decl, exists := p.GetSymbol(name)
		if !ok || !exists || sym != decl {
			t.Fatal(name, sym, decl)
		}
		want, _ := p.Const(name)
		v, ok := q.Const("main." + name)
		if !ok || v.Kind() != want.Kind() || v.ExactString() != want.ExactString() {
			t.Fatal(name, v, want)
		}
	}
}
