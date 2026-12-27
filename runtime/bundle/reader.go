package bundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
)

// Reader opens a trusted image and its manifest as one project. The host
// chooses how to link the bytes. Only absent directory entries can select
// a fallback. Errors from a loader are always final.
type Reader[T any] struct {
	Load func(dir fs.FS, image, manifest []byte) (T, error)

	// LoadBytecode optionally accepts a bare image when the manifest is absent.
	LoadBytecode func([]byte) (T, error)
	// OpenSource optionally opens sources when both files are absent.
	OpenSource func(fs.FS) (T, error)
}

// NewJSONReader decodes the manifest into the type expected by link.
// Pass a runtime.Publisher's Load method to read a runtime.Manifest.
// For custom formats or resource checks, set Reader.Load directly.
func NewJSONReader[T, M any](link func([]byte, M) (T, error)) Reader[T] {
	if link == nil {
		return Reader[T]{}
	}
	return Reader[T]{Load: func(_ fs.FS, data, raw []byte) (T, error) {
		var m M
		if err := json.Unmarshal(raw, &m); err != nil {
			var zero T
			return zero, fmt.Errorf("bundle: decode manifest: %w", err)
		}
		return link(data, m)
	}}
}

// Open requires both files unless the corresponding fallback is set.
// Supply a stable filesystem. With [fs.ReadLinkFS], dangling links
// count as present. Otherwise [fs.Lstat] falls back to [fs.Stat].
func (r Reader[T]) Open(dir fs.FS, image, manifest string) (T, error) {
	var zero T
	if dir == nil || r.Load == nil || image == manifest ||
		!fs.ValidPath(image) || !fs.ValidPath(manifest) || image == "." || manifest == "." {
		return zero, fs.ErrInvalid
	}
	// Two lookups suffice for a source-only directory. A present image
	// rules out source fallback, even if reading the image fails.
	if r.OpenSource != nil {
		if _, err := fs.Lstat(dir, image); err != nil {
			if err = checkAbsent(dir, manifest, err); err == nil {
				return r.OpenSource(dir)
			}
			return zero, err
		}
	}
	data, err := fs.ReadFile(dir, image)
	if err != nil {
		return zero, err
	}
	raw, err := fs.ReadFile(dir, manifest)
	if err != nil {
		if r.LoadBytecode != nil {
			if err = checkAbsent(dir, manifest, err); err == nil {
				return r.LoadBytecode(data)
			}
		}
		return zero, err
	}
	return r.Load(dir, data, raw)
}

// checkAbsent clears ErrNotExist only if name has no directory entry.
func checkAbsent(dir fs.FS, name string, cause error) error {
	if !errors.Is(cause, fs.ErrNotExist) {
		return cause
	}
	_, err := fs.Lstat(dir, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return cause
}
