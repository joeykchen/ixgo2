package upstream

import (
	"fmt"
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const msgPath = "github.com/goplus/ixgo/testdata/msg"

func msgDir() string { return filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata", "msg") }

// TestBuildTags runs the first source with the default context and the
// second with -tags msg. Let go/build resolve the files separately from ixgo.
func (f *replayFixture) loadMessages(s corpus.Script, report *corpus.Report, hosts ixgo2.Bindings) error {
	inputs := scriptsFor(report, s.Path, s.Test, "main")
	if len(inputs) != 2 {
		return fmt.Errorf("%s: got %d main sources", s.Test, len(inputs))
	}
	if s.Source == inputs[1] {
		f.tags = []string{"msg"}
	}
	bc := build.Default
	bc.BuildTags = f.tags
	pkg, err := bc.ImportDir(msgDir(), 0)
	if err != nil {
		return err
	}
	files := ixgo2.SourcePackage{}
	for _, name := range pkg.GoFiles {
		data, err := os.ReadFile(filepath.Join(pkg.Dir, name))
		if err != nil {
			return err
		}
		files[name] = string(data)
	}
	hosts[msgPath] = files
	return nil
}

// Both original main functions must succeed only in their own context.
// Crossing the inputs must expose the same panic payload in both engines.
func TestReplayBuildTags(t *testing.T) {
	var pair corpus.Report
	for _, s := range scanCorpus(t).Scripts {
		if s.Path == "interp_test.go" && s.Test == "TestBuildTags" && s.Package == "main" {
			pair.Scripts = append(pair.Scripts, s)
		}
	}
	if len(pair.Scripts) != 2 {
		t.Fatalf("got %d TestBuildTags scripts", len(pair.Scripts))
	}
	for _, want := range []string{"match", "panic_match"} {
		for _, s := range pair.Scripts {
			if got := replay(s, &pair); got.Status != want {
				t.Errorf("%s:%d: want %s, got %+v", s.Path, s.Line, want, got)
			}
		}
		// Swap which source is run by each of the two contexts.
		slices.Reverse(pair.Scripts)
	}
}
