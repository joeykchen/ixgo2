//go:build !js && !wasip1

package main

import (
	"archive/zip"
	"bytes"
	"go/types"
	"os"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestArchivePackageIdentity(t *testing.T) {
	const root = "example.org/app"
	const model = root + "/model"
	dir := testModule(t, map[string]string{
		"go.mod":               "module " + root + "\n\ngo 1.26.0\n",
		"internal/hidden/h.go": "package hidden;type ID int",
		"model/box.go": `package model
import "example.org/app/internal/hidden"
type Box[T comparable] struct{Key hidden.ID; Value T}
type Alias[T comparable] = Box[T]
const Limit=1<<100
`,
		"model/method.go": "package model;func(b Box[T]) Get()T{return b.Value}",
		"main.go": `package app
import "example.org/app/model"
type Item=model.Alias[string]
func Current()Item{return Item{}}
`,
	})
	files, err := listExports(dir, "js", "wasm", []string{".", "./model"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := files.archive(nil)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := files.archive(nil); err != nil || !bytes.Equal(data, again) {
		t.Fatal("archive changed on regeneration", err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 2 || z.File[0].Name != root+".ixapi" || z.File[1].Name != model+".ixapi" {
		t.Fatal("unexpected archive", err)
	}
	for _, order := range [][]string{{root, model}, {model, root}} {
		src, err := (xgofront.Config{API: data}).AST(map[string][]byte{"main.xgo": []byte("println 42")})
		if err != nil {
			t.Fatal(err)
		}
		pkgs := xgofront.Packages{}
		for _, path := range order {
			p, err := src.Imports.Import(path)
			if err != nil {
				t.Fatal(err)
			}
			pkgs[path] = p
		}
		if _, err := src.Imports.Import(root + "/internal/hidden"); err == nil {
			t.Fatal("transitive package became importable")
		}
		scope := pkgs[model].Scope()
		item := types.Unalias(pkgs[root].Scope().Lookup("Item").Type()).(*types.Named)
		box := scope.Lookup("Box")
		if item.Origin().Obj() != box || item.TypeArgs().At(0) != types.Typ[types.String] || !scope.Lookup("Alias").(*types.TypeName).IsAlias() {
			t.Fatal("lost generic or alias identity", order)
		}
		if scope.Lookup("Limit").(*types.Const).Val().ExactString() != "1267650600228229401496703205376" {
			t.Fatal("lost constant precision")
		}
		for obj, name := range map[types.Object]string{box: "box.go", item.Origin().Method(0): "method.go"} {
			if pos := src.Fset.Position(obj.Pos()); !strings.HasSuffix(pos.Filename, name) {
				t.Errorf("import order %v: %s at %v, want %s", order, obj.Name(), pos, name)
			}
		}
	}
}

func TestIgnoreLegacyArchive(t *testing.T) {
	// Older generators stored the compiler package definition as an ar member.
	const path = "example.org/legacy"
	dir := testModule(t, map[string]string{
		"go.mod": "module " + path + "\n\ngo 1.26.0\n",
		"lib.go": "package legacy;const Answer=42",
	})
	files, err := listExports(dir, "js", "wasm", []string{"."})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(files.archives[path])
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	entry, err := w.Create(path + ".a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := xgofront.Config{API: buf.Bytes()}
	if _, err = cfg.AST(map[string][]byte{"main.xgo": []byte(`import "example.org/legacy"; println legacy.Answer`)}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("expected .ixapi-only imports, got %v", err)
	}
}
