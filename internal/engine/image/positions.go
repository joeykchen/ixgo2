package image

import (
	"errors"
	"go/token"
	"reflect"
	"slices"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

var (
	checkFileLayout sync.Once
	fileLayoutOK    bool
)

// Encode captures source positions before handing the data to the wire codec.
func Encode(files *token.FileSet, img *Program) ([]byte, error) {
	idx, err := snapshotFiles(files)
	if err != nil {
		return nil, err
	}
	return bytecode.Marshal(idx, img)
}

// File positions in a cached frontend include imports from earlier builds.
// Allocate fresh intervals in first-use order, after entry point pruning.
type sourceMap struct {
	files *token.FileSet
	used  *token.FileSet
	bases map[int]int
	next  int
}

func (m *sourceMap) position(pos token.Pos) token.Pos {
	if pos == token.NoPos {
		return token.NoPos
	}
	file := m.files.File(pos)
	if file == nil {
		return token.NoPos
	}
	old := file.Base()
	base := m.bases[old]
	if base == 0 {
		m.used.AddExistingFiles(file)
		base = m.next
		m.next += file.Size() + 1
		m.bases[old] = base
	}
	return pos + token.Pos(base-old)
}

func encodeSnapshot(files *token.FileSet, img *Program) ([]byte, error) {
	m := sourceMap{files, token.NewFileSet(), make(map[int]int), 1}
	for j := range img.Functions {
		fn := &img.Functions[j]
		fn.Entry = m.position(fn.Entry)
		// Locations share the original program's storage. Debug references
		// and function records already belong to the image.
		fn.Locations = slices.Clone(fn.Locations)
		for i, pos := range fn.Locations {
			fn.Locations[i] = m.position(pos)
		}
		for i := range fn.Refs {
			r := &fn.Refs[i]
			r.Pos, r.Decl = m.position(r.Pos), m.position(r.Decl)
		}
	}
	idx, err := snapshotFiles(m.used)
	if err != nil {
		return nil, err
	}
	idx.Base = m.next
	for i := range idx.Files {
		idx.Files[i].Base = m.bases[idx.Files[i].Base]
	}
	slices.SortFunc(idx.Files, func(a, b bytecode.SourceFile) int { return a.Base - b.Base })
	return bytecode.Marshal(idx, img)
}

// FileSet.Write exposes its private snapshot through any. It is the only
// public API that preserves all line directives, including redundant ones
// and those in the middle of a line.
// Write has already copied Lines, so no per-line reflection or copy is needed.
func snapshotFiles(files *token.FileSet) (bytecode.FileIndex, error) {
	var idx bytecode.FileIndex
	err := files.Write(func(raw any) error {
		set := reflect.ValueOf(raw)
		checkFileLayout.Do(func() { fileLayoutOK = fileLayout(set.Type(), reflect.TypeFor[bytecode.FileIndex]()) })
		if !fileLayoutOK {
			return errors.New("ixgo2: unexpected go/token.FileSet layout")
		}
		idx.Base = int(set.Field(0).Int())
		list := set.Field(1)
		if list.IsNil() {
			return nil
		}
		idx.Files = make([]bytecode.SourceFile, list.Len())
		for i := range idx.Files {
			f := list.Index(i)
			dst := &idx.Files[i]
			dst.Name = f.Field(0).String()
			dst.Base = int(f.Field(1).Int())
			dst.Size = int(f.Field(2).Int())
			reflect.ValueOf(&dst.Lines).Elem().Set(f.Field(3))
			infos := f.Field(4)
			if !infos.IsNil() {
				dst.Infos = make([]bytecode.LineDirective, infos.Len())
				for j := range dst.Infos {
					v := infos.Index(j)
					dst.Infos[j] = bytecode.LineDirective{
						Offset: int(v.Field(0).Int()), Filename: v.Field(1).String(),
						Line: int(v.Field(2).Int()), Column: int(v.Field(3).Int()),
					}
				}
			}
		}
		return nil
	})
	return idx, err
}

// Guard positional reads if go/token changes its private snapshot.
func fileLayout(src, dst reflect.Type) bool {
	if src == dst {
		return true
	}
	if src.Kind() == reflect.Slice && dst.Kind() == reflect.Slice {
		return fileLayout(src.Elem(), dst.Elem())
	}
	if src.Kind() != reflect.Struct || dst.Kind() != reflect.Struct || src.NumField() != dst.NumField() {
		return false
	}
	for i := range src.NumField() {
		f, g := src.Field(i), dst.Field(i)
		if f.Name != g.Name || !fileLayout(f.Type, g.Type) {
			return false
		}
	}
	return true
}
