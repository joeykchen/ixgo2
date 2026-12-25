//go:build ixgo2_gotestdir

// Run the pinned Go test directory cases through both ixgo2 entry paths.
package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ix "github.com/joeykchen/ixgo2/runtime"
)

func TestRun(t *testing.T) {
	dir := os.Getenv("IXGO2_GO_TEST")
	if dir == "" {
		dir = filepath.Join(runtime.GOROOT(), "test")
	}
	cases, err := readCases(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if !c.quick {
			continue
		}
		t.Run(c.Level+"/"+c.Name, func(t *testing.T) {
			var out bytes.Buffer
			b := bindings(c.Level, &out)
			p, err := compiler.Compile(c.Name, string(c.src), b)
			if err != nil {
				t.Fatal(err)
			}
			t.Run("source", func(t *testing.T) { run(t, p, &out, c.Want) })
			t.Run("image", func(t *testing.T) { run(t, ixgotest.Rebind(t, p, b), &out, c.Want) })
		})
	}
}

func run(t *testing.T, p *ix.Program, out *bytes.Buffer, want []byte) {
	t.Helper()
	out.Reset()
	const budget = 100_000_000
	instance, err := p.NewWithInitBudget(budget)
	if err != nil {
		t.Fatal(err)
	}
	main := ixgotest.Bind(t, instance, "main")
	main.Budget = budget
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := main.CallContext(ctx); err != nil {
		main.Cancel()
		if exit, ok := errors.AsType[*ix.ExitError](err); !ok || exit.Code != 0 {
			t.Fatalf("%v\n%s", err, out.Bytes())
		}
	}
	if got := bytes.ReplaceAll(out.Bytes(), []byte("\r\n"), []byte("\n")); !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
