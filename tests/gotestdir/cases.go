//go:build ixgo2_gotestdir

package main

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	ix "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

//go:embed baseline.txt
var baseline string

// The exported fields are the input to corpus.py. It runs the probe in a
// separate process for each case, so it needs no copy of the source.
type testCase struct {
	Name, Level, SHA256 string
	Want                []byte
	src                 []byte
	quick               bool
}

func parseCase(line string) (testCase, bool) {
	row, quick := strings.CutSuffix(line, " pr")
	fields := strings.Fields(row)
	if len(fields) != 2 || !filepath.IsLocal(fields[1]) || !strings.HasSuffix(fields[1], ".go") {
		return testCase{}, false
	}
	c := testCase{Name: fields[1], Level: fields[0], quick: quick}
	return c, c.Level == "core" || c.Level == "std" || c.Level == "-" && !quick
}

// Verify the entire pinned corpus before either runner executes any program.
// A missing .out normally means empty output, but dropping a golden file
// with content must still fail even if the program produces nothing.
func readCases(dir string) ([]testCase, error) {
	h := sha256.New()
	seen := map[string]bool{}
	var cases []testCase
	for raw := range strings.Lines(baseline) {
		line := strings.TrimSuffix(raw, "\n")
		c, ok := parseCase(line)
		if !ok || seen[c.Name] {
			return nil, fmt.Errorf("invalid or duplicate baseline row %q", line)
		}
		seen[c.Name] = true
		path := filepath.Join(dir, c.Name)
		var err error
		c.src, err = os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		c.Want, err = os.ReadFile(strings.TrimSuffix(path, ".go") + ".out")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", line, c.src, c.Want)
		c.SHA256 = fmt.Sprintf("%x", sha256.Sum256(c.src))
		cases = append(cases, c)
	}
	const digest = "0997f63a5af6f06ab6dca558f1b837055d92ac5dfcb679ec32cb132a140e8272"
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != digest {
		return nil, fmt.Errorf("Go test inputs changed (%d files, sha256 %s), verify against go1.26.5", len(cases), got)
	}
	return cases, nil
}

func bindings(profile string, out io.Writer) ix.Bindings {
	b := ix.PrintBindings(out)
	if profile == "std" {
		maps.Copy(b, common.Bindings())
		maps.Copy(b, extended.Bindings())
		maps.Copy(b, jsonv1.Bindings())
	}
	return b
}

// Upstream stress tests launch 10,000 goroutines or recurse 10,000 levels.
func corpusConfig(budget int, out io.Writer) ix.InstanceConfig {
	const limit = 1 << 14
	return ix.InstanceConfig{
		Budget:        budget,
		Stdout:        out,
		Env:           map[string]string{"PATH": "/bin"}, // Isolate env.go from the host.
		MaxTasks:      limit,
		MaxCallFrames: limit,
	}
}
