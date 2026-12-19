package frontend_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestAllowUnused(t *testing.T) {
	opt := compiler.Options{AllowUnused: true}
	const src = `package main;import "fmt";func unused()int;func run()int{var i int;return 4}`
	if _, err := compiler.Compile("a.go", src, nil); err == nil {
		t.Fatal("default compilation accepted unused declarations")
	}
	p, err := opt.CompileFiles(map[string]string{"a.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	if v := ixgotest.Invoke(t, i, "run"); v.Int() != 4 {
		t.Fatal(v)
	}
	if _, err = i.Bind("unused"); err == nil {
		t.Fatal("unused declaration created a function")
	}
	for _, bad := range []string{`func missing();func run(){missing()}`, `func bad(){var i int; undefined()}`, `import "absent"`, `func bad(){var i int; var s string=1}`, `func init()`, `func Host()`, `type T int;func(T) f()`} {
		if _, err := opt.CompileFiles(map[string]string{"a.go": "package main;" + bad}, nil); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
