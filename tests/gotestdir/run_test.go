//go:build ixgo2_gotestdir

// Run the pinned Go test directory cases through both ixgo2 entry paths.
package gotestdir_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ix "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

//go:embed baseline.txt
var baseline string

func TestRun(t *testing.T) {
	dir := os.Getenv("IXGO2_GO_TEST")
	if dir == "" {
		dir = filepath.Join(runtime.GOROOT(), "test")
	}
	h := sha256.New()
	seen := map[string]bool{}
	for raw := range strings.Lines(baseline) {
		line := strings.TrimSuffix(raw, "\n")
		fields := strings.Fields(line)
		if len(fields) != 2 && (len(fields) != 3 || fields[2] != "pr") {
			t.Fatalf("invalid baseline row %q", line)
		}
		level, name := fields[0], fields[1]
		if seen[name] || (level != "core" && level != "std" && level != "-") || len(fields) == 3 && level == "-" {
			t.Fatalf("invalid baseline row %q", line)
		}
		seen[name] = true
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(dir, strings.TrimSuffix(name, ".go")+".out"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", line, src, want)
		if len(fields) != 3 {
			continue
		}
		t.Run(level+"/"+name, func(t *testing.T) {
			var out bytes.Buffer
			bindings := ix.PrintBindings(&out)
			if level == "std" {
				maps.Copy(bindings, common.Bindings())
				maps.Copy(bindings, extended.Bindings())
				maps.Copy(bindings, jsonv1.Bindings())
			}
			p, err := compiler.Compile(name, string(src), bindings)
			if err != nil {
				t.Fatal(err)
			}
			t.Run("source", func(t *testing.T) { run(t, p, &out, want) })
			t.Run("image", func(t *testing.T) { run(t, ixgotest.Rebind(t, p, bindings), &out, want) })
		})
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "8e63e19543468827b1e82932f86512065124c063e099738c1bf7eb2b789a45cb" {
		t.Fatalf("Go test inputs changed (%d files, sha256 %s), verify against go1.26.5", len(seen), got)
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
