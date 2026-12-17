package bytecode

import (
	"errors"
	"go/token"
)

// FileIndex preserves the field order of go/token.FileSet.Write records.
// Lines are physical byte offsets. Infos hold //line and /*line*/ directives.
type FileIndex struct {
	Base  int
	Files []SourceFile
}

type SourceFile struct {
	Name  string
	Base  int
	Size  int
	Lines []int
	Infos []LineDirective
}

type LineDirective struct {
	Offset       int
	Filename     string
	Line, Column int
}

var errPositions = errors.New("ixgo2: invalid bytecode source positions")

func (idx *FileIndex) restore() (*token.FileSet, error) {
	files := token.NewFileSet()
	if idx.Base < files.Base() {
		return nil, errPositions
	}
	for _, f := range idx.Files {
		// AddFile panics on overlapping intervals and overflow. Check the
		// exclusive upper bound before forming the sum.
		if f.Base < files.Base() || f.Size < 0 || f.Size >= idx.Base-f.Base {
			return nil, errPositions
		}
		file := files.AddFile(f.Name, f.Base, f.Size)
		// AddFile gives a zero-byte file a single offset 0. SetLines only
		// accepts offsets strictly below the file size.
		if !(f.Size == 0 && len(f.Lines) == 1 && f.Lines[0] == 0) {
			if len(f.Lines) > 0 && f.Lines[0] < 0 || !file.SetLines(f.Lines) {
				return nil, errPositions
			}
		}
		prev := -1
		for _, d := range f.Infos {
			if d.Offset <= prev || d.Offset >= f.Size || d.Line < 1 || d.Column < 0 {
				return nil, errPositions
			}
			file.AddLineColumnInfo(d.Offset, d.Filename, d.Line, d.Column)
			prev = d.Offset
		}
	}
	// RemoveFile leaves the next base unchanged, even for the last file.
	if files.Base() < idx.Base {
		files.RemoveFile(files.AddFile("", idx.Base-1, 0))
	}
	return files, nil
}
