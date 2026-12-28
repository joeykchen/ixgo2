// Package ixgotest runs small scripts through the public ixgo2 API.
package ixgotest

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Player validates bindings before inspecting a bytecode image.
func Player(t testing.TB, bindings x.Bindings, entries ...string) x.Host {
	t.Helper()
	h, err := x.NewHost(x.LoadOptions{}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	h.Entries = entries
	return h
}

// Compile inserts a package clause at line 1 of script.go.
func Compile(t testing.TB, src string, bindings x.Bindings) *x.Program {
	t.Helper()
	p, err := compiler.Compile("script.go", "package main\n"+src, bindings)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// CompileMethods exposes methods to the host.
func CompileMethods(t testing.TB, src string) *x.Program {
	t.Helper()
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"main.go": "package main\n" + src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Instantiate allocates an instance before initialization.
func Instantiate(t testing.TB, p *x.Program) *x.Instance {
	t.Helper()
	i, err := p.Instantiate(x.InstanceConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func New(t testing.TB, p *x.Program) *x.Instance {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func Bind(t testing.TB, i *x.Instance, name string) *x.Func {
	t.Helper()
	f, err := i.Bind(name)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Func binds a function on a fresh instance.
func Func(t testing.TB, p *x.Program, name string) *x.Func {
	t.Helper()
	return Bind(t, New(t, p), name)
}

func GoFunc(t testing.TB, f *x.Func) any {
	t.Helper()
	fn, err := f.GoFunc()
	if err != nil {
		t.Fatal(err)
	}
	return fn
}

func Call(t testing.TB, f *x.Func, args ...x.Value) x.Value {
	t.Helper()
	v, err := f.Call(args...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func Invoke(t testing.TB, i *x.Instance, name string, args ...x.Value) x.Value {
	t.Helper()
	v, err := i.CallOnce(name, args...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Run calls a named function on a fresh instance.
func Run(t testing.TB, p *x.Program, name string, args ...x.Value) x.Value {
	t.Helper()
	return Call(t, Func(t, p, name), args...)
}

func Marshal(t testing.TB, p *x.Program) []byte {
	t.Helper()
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// RoundTrip discards the input buffer to catch references retained by the loader.
func RoundTrip(t testing.TB, p *x.Program) *x.Program {
	t.Helper()
	data := Marshal(t, p)
	q, err := x.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	clear(data)
	return q
}

// Rebind links the image against the supplied host bindings.
func Rebind(t testing.TB, p *x.Program, bindings x.Bindings) *x.Program {
	t.Helper()
	q, err := (x.LoadOptions{}).LoadBytecode(Marshal(t, p), bindings)
	if err != nil {
		t.Fatal(err)
	}
	return q
}
