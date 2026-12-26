// Package txtar reads single-file programs and multi-file source archives.
package txtar

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"golang.org/x/tools/txtar"
)

// FileSet lists source files in input order. NoHeader indicates an
// implicit first file named ProgName. Treat the archive as read-only.
type FileSet struct {
	ProgName string
	NoHeader bool
	Files    []string
	archive  txtar.Archive
}

// SplitFiles treats a nonblank preamble as source code. The caller chooses
// its file name. Explicit names in the input must be clean relative paths.
// The returned files may share storage with data.
func SplitFiles(data []byte, progName string) (*FileSet, error) {
	const maxFiles = 20
	a := txtar.Parse(data)
	implicit := len(bytes.TrimSpace(a.Comment)) > 0
	n := len(a.Files)
	if implicit {
		n++
	}
	if n > maxFiles {
		return nil, fmt.Errorf("too many files in txtar archive (%d exceeds limit of %d)", n, maxFiles)
	}
	b := archiveBuilder{archive: txtar.Archive{Comment: a.Comment}, seen: make(map[string]struct{}, n)}
	if implicit {
		b.add(progName, a.Comment)
	}
	for _, f := range a.Files {
		if err := b.addChecked(f.Name, f.Data); err != nil {
			return nil, err
		}
	}
	return &FileSet{ProgName: progName, NoHeader: implicit, Files: b.files, archive: b.archive}, nil
}

type archiveBuilder struct {
	files   []string
	archive txtar.Archive
	seen    map[string]struct{}
}

func (b *archiveBuilder) add(name string, data []byte) {
	b.seen[name] = struct{}{}
	b.files = append(b.files, name)
	b.archive.Files = append(b.archive.Files, txtar.File{Name: name, Data: data})
}

func (b *archiveBuilder) addChecked(name string, data []byte) error {
	if err := checkName(name); err != nil {
		return err
	}
	if _, exists := b.seen[name]; exists {
		return fmt.Errorf("duplicate file name %q", name)
	}
	b.add(name, data)
	return nil
}

func checkName(name string) error {
	if len(name) > 200 {
		return fmt.Errorf("file name too long")
	}
	// Report excessive depth for clean relative paths before checking
	// for leading parent components. Both cases must reject the archive.
	clean := !path.IsAbs(name) && path.Clean(name) == name &&
		!strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == '\\' })
	if clean && strings.Count(name, "/") >= 10 {
		return fmt.Errorf("file name %q too deep", name)
	}
	if !clean || name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("invalid file name %q", name)
	}
	return nil
}

// Data returns the contents of name or nil for an unknown file.
func (s *FileSet) Data(name string) []byte {
	for _, file := range s.archive.Files {
		if file.Name == name {
			return file.Data[:len(file.Data):len(file.Data)]
		}
	}
	return nil
}

// FS exposes the files as a read-only tree. The implicit program name
// must also be valid here, and no file may shadow a directory.
func (s *FileSet) FS() (fs.FS, error) {
	if s.NoHeader {
		if err := checkName(s.ProgName); err != nil {
			return nil, err
		}
	}
	return txtar.FS(&s.archive)
}
