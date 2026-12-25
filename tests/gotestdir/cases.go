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

func readCases(dir string) ([]testCase, error) {
	h := sha256.New()
	seen := map[string]bool{}
	var cases []testCase
	for raw := range strings.Lines(baseline) {
		line := strings.TrimSuffix(raw, "\n")
		fields := strings.Fields(line)
		if len(fields) != 2 && (len(fields) != 3 || fields[2] != "pr") {
			return nil, fmt.Errorf("invalid baseline row %q", line)
		}
		level, name := fields[0], fields[1]
		quick := len(fields) == 3
		if seen[name] || level != "core" && level != "std" && (level != "-" || quick) {
			return nil, fmt.Errorf("invalid baseline row %q", line)
		}
		seen[name] = true
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		want, err := os.ReadFile(filepath.Join(dir, strings.TrimSuffix(name, ".go")+".out"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", line, src, want)
		cases = append(cases, testCase{Name: name, Level: level, SHA256: fmt.Sprintf("%x", sha256.Sum256(src)), Want: want, src: src, quick: quick})
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "8e63e19543468827b1e82932f86512065124c063e099738c1bf7eb2b789a45cb" {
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
