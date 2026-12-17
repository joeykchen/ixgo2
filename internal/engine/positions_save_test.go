package engine

import (
	"go/token"
	"slices"
	"testing"

	"github.com/goplus/ixgo2/internal/bytecode"
)

type positionImage struct{}

func (*positionImage) Transfer(*bytecode.Stream) {}

func TestFileSetSnapshot(t *testing.T) {
	files := token.NewFileSet()
	empty, err := snapshotFiles(files)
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

	idx, err := snapshotFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Files) != 4 || len(idx.Files[3].Infos) != 3 || !slices.Equal(idx.Files[3].Lines, f.Lines()) {
		t.Fatal(idx)
	}
	data, err := MarshalImage(files, &positionImage{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := bytecode.Unmarshal(data, &positionImage{})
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
	again, err := snapshotFiles(got)
	if err != nil || again.Files[1].Lines != nil || again.Files[2].Lines == nil || !slices.Equal(again.Files[3].Infos, idx.Files[3].Infos) {
		t.Fatal(again, err)
	}
}
