package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/embed"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Negative tests remain rejected in TestReplay. Check them independently
// with the same package root and exact diagnostic, including line and column.
func TestReplayEmbedErrors(t *testing.T) {
	report := scanCorpus(t)
	root := os.Getenv("IXGO_TEST_ROOT")
	filename := filepath.Join(root, "main.go")
	for _, tc := range []struct{ name, reason string }{
		{"NoMatching", "no matching files found"},
		{"MultipleVars", "cannot apply to multiple vars"},
		{"Misplaced", "misplaced go:embed directive"},
		{"CannotApply", "cannot apply to var of type [][]byte"},
		{"VarWithInitializer", "cannot apply to var with initializer"},
		{"MultipleFiles", "multiple files for type []byte"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := scriptsFor(report, "embed_test.go", "TestEmbedError"+tc.name, "main")
			if len(sources) != 1 {
				t.Fatalf("expected one script, got %d", len(sources))
			}
			_, ref := ixgo.RunFile(filename, sources[0], nil, 0)
			_, err := compiler.CompileFilesWithEmbed(map[string]string{filename: sources[0]}, nil, os.DirFS(root))
			if ref == nil || err == nil || !strings.Contains(ref.Error(), tc.reason) || ref.Error() != err.Error() {
				t.Fatalf("ixgo %v, ixgo2 %v, want %s", ref, err, tc.reason)
			}
			t.Log(err)
		})
	}
}

func TestReplayEmbedData(t *testing.T) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT to select the embed fixtures")
	}
	const src = `package main
import _ "embed"
type Data []byte
type Text string
//go:embed "testdata/embed/testdata/data1.txt"
var first Text
var (
	//go:embed testdata/embed/testdata/sub/data2.*
	second Data
)
func main(){
	if first!="hello data1" || string(second)!="sub data2" {panic("incorrect data")}
}`
	filename := filepath.Join(root, "main.go")
	if _, err := ixgo.RunFile(filename, src, nil, 0); err != nil {
		t.Fatal(err)
	}
	runEmbedPackage(t, root, filename, src)
}

// Replay the complete TestEmbed package, including nested files and aliases.
func TestReplayEmbedPackage(t *testing.T) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT to select the embed fixtures")
	}
	dir := filepath.Join(root, "testdata", "embed")
	if _, err := ixgo.Run(dir, nil, 0); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "embed.go")
	src, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	runEmbedPackage(t, dir, filename, string(src))
}

func runEmbedPackage(t *testing.T, dir, filename, src string) {
	t.Helper()
	p, err := compiler.CompileFilesWithEmbed(map[string]string{filename: src}, nil, os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*ixgo2.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 1} {
			if err := runHosted(t, prog, budget, false); err != nil {
				t.Fatal(err)
			}
		}
	}
}
