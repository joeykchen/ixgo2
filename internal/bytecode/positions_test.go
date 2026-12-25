package bytecode

import (
	"go/token"
	"math"
	"slices"
	"testing"
)

func TestFileIndexWireLayout(t *testing.T) {
	// Legacy FileSet.Write record with a column-less directive at offset 1.
	wire := []byte{3, 14, 2, 31, 1, 'a', 2, 10, 3, 0, 6, 2, 7, 2, 1, 'x', 24}
	var idx FileIndex
	DecodeFileIndex(newReader(wire), &idx)
	files, err := idx.restore()
	if err != nil {
		t.Fatal(err)
	}
	if got := files.Position(2); got != (token.Position{Filename: "x", Line: 12, Offset: 1}) {
		t.Fatal(got)
	}
	w := newWriter()
	EncodeFileIndex(w, &idx)
	if !slices.Equal(w.data, wire) {
		t.Fatalf("file index changed: %x", w.data)
	}
}

func TestInvalidFileIndex(t *testing.T) {
	for _, f := range []SourceFile{
		{Base: 1}, // overlaps the first file
		{Base: 2, Size: -1},
		{Base: 2, Size: math.MaxInt},
		{Base: 2, Size: 4, Lines: []int{0, 4}},
		{Base: 2, Size: 4, Lines: []int{0, 3, 2}},
		{Base: 2, Size: 4, Infos: []LineDirective{{Offset: 4, Line: 1}}},
		{Base: 2, Size: 4, Infos: []LineDirective{{Offset: 2, Line: 1}, {Offset: 1, Line: 2}}},
	} {
		idx := FileIndex{Base: 7, Files: []SourceFile{{Base: 1}, f}}
		if got, err := idx.restore(); err == nil || got != nil {
			t.Fatalf("accepted %+v", f)
		}
	}
}
