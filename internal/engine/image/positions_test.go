package image

import (
	"go/token"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestFileSetSnapshot(t *testing.T) {
	files := token.NewFileSet()
	empty, err := snapshotFiles(files, nil)
	if err != nil || empty.Base != 1 || empty.Files != nil {
		t.Fatal(empty, err)
	}
	files.AddFile("empty", -1, 0)
	files.AddFile("empty-nil", -1, 0).SetLines(nil)
	files.AddFile("empty-slice", -1, 0).SetLines([]int{})
	f := files.AddFile("original.go", 20, 30)
	f.SetLines([]int{0, 6, 14, 19})
	f.AddLineColumnInfo(0, "original.go", 1, 1) // redundant, but part of the image
	f.AddLineColumnInfo(6, "mapped.go", 100, 0)
	f.AddLineColumnInfo(8, "middle.go", 200, 4)
	files.RemoveFile(files.AddFile("removed", -1, 12))

	idx, err := snapshotFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Files) != 4 || len(idx.Files[3].Infos) != 3 || !slices.Equal(idx.Files[3].Lines, f.Lines()) {
		t.Fatal(idx)
	}
	data, err := Encode(files, &Program{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data, &Program{})
	if err != nil || got.Base() != files.Base() {
		t.Fatal(got, err)
	}
	for p := token.Pos(1); p < token.Pos(files.Base()); p++ {
		for _, adjust := range []bool{false, true} {
			if have, want := got.PositionFor(p, adjust), files.PositionFor(p, adjust); have != want {
				t.Fatalf("position %d (adjust %v) = %v, want %v", p, adjust, have, want)
			}
		}
	}
	again, err := snapshotFiles(got, nil)
	if err != nil || again.Files[1].Lines != nil || again.Files[2].Lines == nil || !slices.Equal(again.Files[3].Infos, idx.Files[3].Infos) {
		t.Fatal(again, err)
	}
}

// The location window is shared with a live function before encoding.
// A debug declaration can be the sole reference to another source file.
func TestSnapshotPositionOrder(t *testing.T) {
	files := token.NewFileSet()
	first := files.AddFile("first.go", -1, 12)
	files.AddFile("unused.go", -1, 17)
	decl := files.AddFile("types.go", 50, 20)
	body := files.AddFile("main.go", 200, 30)
	body.SetLines([]int{0, 5, 15})
	body.AddLineColumnInfo(7, "mapped.xgo", 100, 16)
	locations := []token.Pos{token.NoPos, body.Pos(9), first.Pos(4), body.Pos(body.Size())}
	original := slices.Clone(locations)
	sig := &bytecode.DebugSignature{
		Params:  []bytecode.DebugField{{Pos: decl.Pos(8), Name: "x", Basic: 2}},
		Results: []bytecode.DebugField{{Pos: decl.Pos(15), Basic: 2}},
	}
	img := Program{Functions: []engine.FunctionImage{{
		Entry: first.Pos(3), Locations: locations,
		Refs: []engine.DebugRef{
			{Decl: decl.Pos(4), Pos: body.Pos(10), Signature: sig},
			{Decl: decl.Pos(4), Pos: body.Pos(18), Signature: sig},
		},
	}}}
	data, err := encodeSnapshot(files, &img)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(locations, original) {
		t.Fatal("modified live instruction locations")
	}
	var got Program
	out, err := Decode(data, &got)
	if err != nil {
		t.Fatal(err)
	}
	fn := got.Functions[0]
	if out.Base() != 1+first.Size()+1+body.Size()+1+decl.Size()+1 || out.File(token.Pos(first.Size()+2)).Name() != "main.go" {
		t.Fatal("unexpected file order or unused files")
	}
	check := func(before, after token.Pos) {
		t.Helper()
		for _, adjust := range []bool{false, true} {
			if want, have := files.PositionFor(before, adjust), out.PositionFor(after, adjust); have != want {
				t.Fatalf("%d -> %d: %v, want %v", before, after, have, want)
			}
		}
	}
	check(first.Pos(3), fn.Entry)
	check(decl.Pos(4), fn.Refs[0].Decl)
	check(body.Pos(10), fn.Refs[0].Pos)
	if sig.Params[0].Pos != decl.Pos(8) || sig.Results[0].Pos != decl.Pos(15) {
		t.Fatal("modified live signature")
	}
	if fn.Refs[0].Signature != fn.Refs[1].Signature {
		t.Fatal("remapping duplicated a shared signature")
	}
	check(decl.Pos(8), fn.Refs[0].Signature.Params[0].Pos)
	check(decl.Pos(15), fn.Refs[0].Signature.Results[0].Pos)
	for j, pos := range original {
		check(pos, fn.Locations[j])
	}
}
