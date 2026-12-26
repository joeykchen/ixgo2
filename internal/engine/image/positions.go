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
	return encodeFiles(files, img, nil)
}

func encodeFiles(files *token.FileSet, img *Program, positions *sourceMap) ([]byte, error) {
	idx, err := snapshotFiles(files, positions)
	if err != nil {
		return nil, err
	}
	return bytecode.Marshal(idx, img, encodeProgram)
}

// File positions in a cached frontend include imports from earlier builds.
// Allocate fresh intervals in first-use order, after entry point pruning.
type sourceMap struct {
	files      *token.FileSet
	used       *token.FileSet
	bases      map[int]fileLocation
	signatures map[*bytecode.DebugSignature]*bytecode.DebugSignature
	prefix     int // end of the contiguous, unchanged prefix
	next       int // next base after the first gap
}

type fileLocation struct{ index, base int }

// FileSet.Write copies every file, including line directives. Restrict
// its input to the live files without indexing the unchanged prefix.
func (m *sourceMap) split() {
	m.used = token.NewFileSet()
	m.next = m.prefix
	for f := range m.files.Iterate {
		if f.Base() >= m.prefix {
			break
		}
		m.used.AddExistingFiles(f)
	}
}

func (m *sourceMap) position(pos token.Pos) token.Pos {
	if int(pos) < m.prefix {
		return pos
	}
	file := m.files.File(pos)
	if file == nil {
		return token.NoPos
	}
	old := file.Base()
	if m.used == nil {
		if old == m.prefix {
			m.prefix += file.Size() + 1
			return pos
		}
		m.split()
		m.bases = make(map[int]fileLocation)
	}
	loc := m.bases[old]
	if loc.base == 0 {
		m.used.AddExistingFiles(file)
		loc = fileLocation{len(m.bases), m.next}
		m.bases[old] = loc
		m.next += file.Size() + 1
	}
	return pos + token.Pos(loc.base-old)
}

// Copy shared locations only if a position actually moves.
func (m *sourceMap) locations(src []token.Pos) []token.Pos {
	var dst []token.Pos
	for i, pos := range src {
		if mapped := m.position(pos); mapped != pos {
			if dst == nil {
				dst = slices.Clone(src)
			}
			dst[i] = mapped
		}
	}
	if dst == nil {
		return src
	}
	return dst
}

// A declaration may be shared by several live call sites. Remap the
// snapshot without changing the compiler or a concurrently running program.
func (m *sourceMap) signature(s *bytecode.DebugSignature) *bytecode.DebugSignature {
	if mapped := m.signatures[s]; mapped != nil {
		return mapped
	}
	moved := false
	fields := func(src []bytecode.DebugField) []bytecode.DebugField {
		var dst []bytecode.DebugField
		for i, f := range src {
			if pos := m.position(f.Pos); pos != f.Pos {
				if dst == nil {
					dst = slices.Clone(src)
					moved = true
				}
				dst[i].Pos = pos
			}
		}
		if dst == nil {
			return src
		}
		return dst
	}
	params, results := fields(s.Params), fields(s.Results)
	if !moved {
		return s
	}
	if m.signatures == nil {
		m.signatures = make(map[*bytecode.DebugSignature]*bytecode.DebugSignature)
	}
	mapped := &bytecode.DebugSignature{Params: params, Results: results}
	m.signatures[s] = mapped
	return mapped
}

func encodeSnapshot(files *token.FileSet, img *Program) ([]byte, error) {
	m := sourceMap{files: files, prefix: 1}
	limit := files.Base()
	for j := range img.Functions {
		fn := &img.Functions[j]
		fn.Entry = m.position(fn.Entry)
		if m.prefix == limit {
			return Encode(files, img)
		}
		fn.Locations = m.locations(fn.Locations)
		for i := range fn.Refs {
			r := &fn.Refs[i]
			r.Pos, r.Decl = m.position(r.Pos), m.position(r.Decl)
			if r.Signature != nil {
				r.Signature = m.signature(r.Signature)
			}
		}
	}
	if m.used == nil {
		m.split()
	}
	return encodeFiles(m.used, img, &m)
}

// FileSet.Write exposes its private snapshot through any. It is the only
// public API that preserves all line directives, including redundant ones
// and those in the middle of a line.
// Write has already copied Lines, so no per-line reflection or copy is needed.
func snapshotFiles(files *token.FileSet, m *sourceMap) (bytecode.FileIndex, error) {
	var idx bytecode.FileIndex
	err := files.Write(func(raw any) error {
		set := reflect.ValueOf(raw)
		checkFileLayout.Do(func() { fileLayoutOK = fileLayout(set.Type(), reflect.TypeFor[bytecode.FileIndex]()) })
		if !fileLayoutOK {
			return errors.New("ixgo2: unexpected go/token.FileSet layout")
		}
		idx.Base = int(set.Field(0).Int())
		if m != nil {
			idx.Base = m.next
		}
		list := set.Field(1)
		if list.IsNil() {
			return nil
		}
		idx.Files = make([]bytecode.SourceFile, list.Len())
		for i := range idx.Files {
			f := list.Index(i)
			loc := fileLocation{i, int(f.Field(1).Int())}
			if m != nil && loc.base >= m.prefix {
				loc = m.bases[loc.base]
				loc.index += len(idx.Files) - len(m.bases)
			}
			dst := &idx.Files[loc.index]
			dst.Name = f.Field(0).String()
			dst.Base = loc.base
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
