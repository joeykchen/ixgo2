// Package bundle checks files distributed alongside trusted bytecode.
// The host chooses the directory layout and manifest encoding. Digests
// detect drift between builds. They do not authenticate a distribution.
package bundle

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

// Resources selects regular files in a directory relative to the project.
// Names in the inventory include the directory prefix. The zero value
// selects the whole project apart from the two standard release files
// at its root. A missing directory has an empty inventory.
// Symlinks are skipped. As with fs.WalkDir, supply a trusted filesystem.
type Resources struct {
	Root       string
	SkipHidden bool // Ignore names beginning with a dot, including subtrees.
}

// ValidSHA256 reports whether s is a hex-encoded SHA-256 digest.
func ValidSHA256(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	var digest [sha256.Size]byte
	_, err := hex.Decode(digest[:], []byte(s))
	return err == nil
}

// Digests inventories the selected files with one reusable streaming buffer.
func (r Resources) Digests(dir fs.FS) (map[string]string, error) {
	files := make(map[string]string)
	err := r.walk(dir, func(name, sum string) error {
		files[name] = sum
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// Validate checks only the inventory, for hosts that verify the bytes
// separately. Use Verify to check the actual resource set as well.
func (r Resources) Validate(files map[string]string) error {
	root := cmp.Or(r.Root, ".")
	if !fs.ValidPath(root) || files == nil {
		return fs.ErrInvalid
	}
	for name, digest := range files {
		relative := name
		if root != "." {
			relative = strings.TrimPrefix(name, root+"/")
			if relative == name {
				return fmt.Errorf("bundle: resource %q outside %q", name, root)
			}
		}
		if releaseFile(name) || !fs.ValidPath(relative) || relative == "." || !ValidSHA256(digest) ||
			r.SkipHidden && (strings.HasPrefix(relative, ".") || strings.Contains(relative, "/.")) {
			return fmt.Errorf("bundle: invalid resource %q", name)
		}
	}
	return nil
}

// Verify compares the entire resource set with files without modifying it.
// Matching inventories need no second table or additional filesystem pass.
func (r Resources) Verify(dir fs.FS, files map[string]string) error {
	if err := r.Validate(files); err != nil {
		return err
	}
	count := 0
	err := r.walk(dir, func(name, digest string) error {
		if files[name] != digest {
			return fmt.Errorf("bundle: unexpected or changed resource %q", name)
		}
		count++
		return nil
	})
	if err != nil || count == len(files) {
		return err
	}
	for name := range files {
		if info, err := fs.Lstat(dir, name); err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("bundle: missing resource %q", name)
		}
	}
	return errors.New("bundle: resource inventory mismatch")
}

func releaseFile(name string) bool { return name == BytecodeFile || name == ManifestFile }

func (r Resources) walk(dir fs.FS, visit func(string, string) error) error {
	root := cmp.Or(r.Root, ".")
	if dir == nil || !fs.ValidPath(root) {
		return fs.ErrInvalid
	}
	// Expose only Read. A file's WriteTo may allocate a fresh buffer.
	var src struct{ io.Reader }
	var buf []byte
	h := sha256.New()
	return fs.WalkDir(dir, root, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == root && d == nil && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if name == root {
			if !d.IsDir() {
				return fmt.Errorf("bundle: resource root %q is not a directory", root)
			}
			return nil
		}
		if r.SkipHidden && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if releaseFile(name) || !d.Type().IsRegular() {
			return nil
		}
		f, err := dir.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		if buf == nil {
			buf = make([]byte, 32<<10)
		}
		src.Reader = f
		h.Reset()
		if _, err := io.CopyBuffer(h, &src, buf); err != nil {
			return err
		}
		return visit(name, hex.EncodeToString(h.Sum(buf[:0])))
	})
}
