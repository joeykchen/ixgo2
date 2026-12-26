package session_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/examples/session"
	x "github.com/joeykchen/ixgo2/runtime"
)

func open(t *testing.T, p *x.Program) *session.Session {
	t.Helper()
	s, err := session.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRestart(t *testing.T) {
	cleaned := 0
	b := x.Bindings{
		"frame": x.Yield{},
		"visit": func(cb func()) { defer func() { cleaned++ }(); cb() },
	}
	p, err := compiler.Compile("game.go", `package main
func visit(func())
var score int
func Step() int {
	visit(func(){score++;frame()})
	return score
}`, b)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalEntryPoints(p, "Step")
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		cleaned = 0
		one := open(t, program)
		late := one.Advance
		if _, err := one.Advance(); err != x.ErrYield {
			t.Fatal(err)
		}
		for range 2 {
			if err := one.Close(); err != nil || cleaned != 1 {
				t.Fatal(err, cleaned)
			}
		}
		two := open(t, program)
		if _, err := late(); err != x.ErrReleased {
			t.Fatal(err)
		}
		for _, want := range []int{1, 2} {
			if _, err := two.Advance(); err != x.ErrYield {
				t.Fatal(err)
			}
			v, err := two.Advance()
			if err != nil || v.Int() != want {
				t.Fatal(v, err)
			}
		}
		if err := two.Close(); err != nil || cleaned != 3 {
			t.Fatal(err, cleaned)
		}
	}
}

func TestStartupFailure(t *testing.T) {
	p, err := compiler.Compile("game.go", `package main
func init(){panic("failed")}
func Step(){}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := session.Open(p); s != nil || err == nil {
		t.Fatal(s, err)
	}
}
