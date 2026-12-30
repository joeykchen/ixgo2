package image

import (
	"errors"
	"go/token"
	"reflect"
	"slices"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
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
	return bytecode.Marshal(idx, img, writeProgram)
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
	return m.relocate(pos)
}

func (m *sourceMap) relocate(pos token.Pos) token.Pos {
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

// Locations and debug fields may still belong to the live program.
// Copy their backing array on the first edit only.
func remapPositions[T any](m *sourceMap, src []T, at func(*T) *token.Pos) ([]T, bool) {
	moved := false
	for i := range src {
		p := at(&src[i])
		if next := m.position(*p); next != *p {
			if !moved {
				src = slices.Clone(src)
				p = at(&src[i])
				moved = true
			}
			*p = next
		}
	}
	return src, moved
}

func (m *sourceMap) remapFields(src []bytecode.DebugField) ([]bytecode.DebugField, bool) {
	return remapPositions(m, src, func(field *bytecode.DebugField) *token.Pos { return &field.Pos })
}

func (m *sourceMap) signature(s *bytecode.DebugSignature) *bytecode.DebugSignature {
	if mapped := m.signatures[s]; mapped != nil {
		return mapped
	}
	params, movedParams := m.remapFields(s.Params)
	results, movedResults := m.remapFields(s.Results)
	if !movedParams && !movedResults {
		return s
	}
	if m.signatures == nil {
		m.signatures = make(map[*bytecode.DebugSignature]*bytecode.DebugSignature)
	}
	mapped := &bytecode.DebugSignature{Params: params, Results: results}
	m.signatures[s] = mapped
	return mapped
}

// Reserve one block for the remaining functions on the first reference edit.
func newRefBuffer(funcs []engine.FunctionImage) []engine.DebugRef {
	total := 0
	for i := range funcs {
		total += len(funcs[i].Refs)
	}
	return make([]engine.DebugRef, total)
}

func encodeSnapshot(files *token.FileSet, img *Program) ([]byte, error) {
	m := sourceMap{files: files, prefix: 1}
	limit := files.Base()
	var refs []engine.DebugRef
	for j := range img.Functions {
		fn := &img.Functions[j]
		fn.Entry = m.position(fn.Entry)
		if m.prefix == limit {
			return Encode(files, img)
		}
		fn.Locations, _ = remapPositions(&m, fn.Locations, func(p *token.Pos) *token.Pos { return p })
		for i, r := range fn.Refs {
			r.Pos, r.Decl = m.position(r.Pos), m.position(r.Decl)
			if r.Signature != nil {
				r.Signature = m.signature(r.Signature)
			}
			if refs == nil {
				src := &fn.Refs[i]
				if r.Pos == src.Pos && r.Decl == src.Decl && r.Signature == src.Signature {
					continue
				}
				// Only this function's unchanged prefix needs copying.
				refs = newRefBuffer(img.Functions[j:])
				copy(refs, fn.Refs[:i])
			}
			refs[i] = r
		}
		if n := len(fn.Refs); refs != nil && n != 0 {
			fn.Refs, refs = refs[:n:n], refs[n:]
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
		list := set.Field(1)
		// FileSet.Write sorts by original base. Only the suffix needs
		// reordering, and its indexes are relative to the first gap.
		prefix := list.Len()
		idx.Base = int(set.Field(0).Int())
		if m != nil {
			idx.Base = m.next
			prefix -= len(m.bases)
		}
		if list.IsNil() {
			return nil
		}
		idx.Files = make([]bytecode.SourceFile, list.Len())
		for i := range idx.Files {
			f := list.Index(i)
			loc := fileLocation{i, int(f.Field(1).Int())}
			if i >= prefix {
				loc = m.bases[loc.base]
				loc.index += prefix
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
