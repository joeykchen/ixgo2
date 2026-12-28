package xgo

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sync"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Builder compiles entry files for a framework. NewHost supplies a private
// default host, created on first use and shared across builds. Options run
// on an isolated copy before file discovery. Check may reject a source set.
// Wrap adapts the result without running the program.
//
// Set the fields before first use. Do not copy a Builder after first use.
type Builder[T any] struct {
	NewHost func() Host
	Check   func(map[string][]byte) error
	Wrap    func(*ixgo2.Program) T

	once sync.Once
	base Host
}

func (b *Builder[T]) host(opts []Option) (*Host, error) {
	if b.NewHost == nil || b.Wrap == nil {
		return nil, errors.New("xgo: builder requires NewHost and Wrap")
	}
	b.once.Do(func() { b.base = b.NewHost() })
	if len(opts) == 0 {
		return &b.base, nil
	}
	return b.base.With(opts...)
}

// ReadFiles selects entry files using the default host.
func (b *Builder[T]) ReadFiles(dir fs.FS) (map[string][]byte, error) {
	h, err := b.host(nil)
	if err != nil {
		return nil, err
	}
	return h.ReadFiles(dir)
}

// Open selects and compiles entry files using the same configured host.
// Use Host.CompileFS to resolve imports from the local module.
func (b *Builder[T]) Open(dir fs.FS, opts ...Option) (T, error) {
	return b.open(dir, nil, opts)
}

// SourceDigests identifies the selected entry files and the API archive.
// It does not cover dependencies, native implementations or hook effects.
type SourceDigests struct {
	SourceSHA256 string
	APISHA256    string
}

// OpenForRelease fingerprints the inputs of Open before source hooks run.
// It reads the files once and returns zero digests if compilation fails.
func (b *Builder[T]) OpenForRelease(dir fs.FS, opts ...Option) (T, SourceDigests, error) {
	var inputs SourceDigests
	p, err := b.open(dir, &inputs, opts)
	if err != nil {
		return p, SourceDigests{}, err
	}
	return p, inputs, nil
}

func (b *Builder[T]) open(dir fs.FS, inputs *SourceDigests, opts []Option) (T, error) {
	var zero T
	if dir == nil {
		return zero, fs.ErrInvalid
	}
	h, err := b.host(opts)
	if err != nil {
		return zero, err
	}
	files, err := h.ReadFiles(dir)
	if err != nil {
		return zero, err
	}
	if inputs != nil {
		hash := sha256.New()
		for _, name := range slices.Sorted(maps.Keys(files)) {
			fmt.Fprintf(hash, "%q %x\n", name, sha256.Sum256(files[name]))
		}
		inputs.SourceSHA256 = fmt.Sprintf("%x", hash.Sum(nil))
		inputs.APISHA256 = fmt.Sprintf("%x", sha256.Sum256(h.Frontend.API))
	}
	return b.compile(*h, files, nil)
}

// Compile builds an in-memory package without caching it.
func (b *Builder[T]) Compile(files map[string][]byte, opts ...Option) (T, error) {
	return b.build(files, opts, nil)
}

// Editor keeps the last successful build of one source package. Use
// Builder.NewEditor to fix its options. Serialize edits and create a new
// editor when the framework or any imported dependency changes.
type Editor[T any] struct {
	builder *Builder[T]
	opts    []Option
	program T
	matches func(map[string][]byte) bool
}

// NewEditor starts an empty editing session with a copy of opts.
func (b *Builder[T]) NewEditor(opts ...Option) *Editor[T] {
	return &Editor[T]{builder: b, opts: slices.Clone(opts)}
}

// Matches reports whether the last successful build selected the same sources.
func (e *Editor[T]) Matches(files map[string][]byte) bool {
	return e.matches != nil && e.matches(files)
}

// Compile reuses the wrapped program across asset-only edits. Even a failed
// edit evicts the old program. No instance state is cached by the editor.
func (e *Editor[T]) Compile(files map[string][]byte) (T, error) {
	if e.Matches(files) {
		return e.program, nil
	}
	var zero T
	e.program, e.matches = zero, nil
	if e.builder == nil {
		return zero, errors.New("xgo: editor requires Builder.NewEditor")
	}
	return e.builder.build(files, e.opts, e)
}

func (b *Builder[T]) build(files map[string][]byte, opts []Option, e *Editor[T]) (T, error) {
	h, err := b.host(opts)
	if err != nil {
		var zero T
		return zero, err
	}
	return b.compile(*h, files, e)
}

func (b *Builder[T]) compile(h Host, files map[string][]byte, e *Editor[T]) (T, error) {
	var zero T
	if b.Check != nil {
		if err := b.Check(files); err != nil {
			return zero, err
		}
	}
	if e != nil {
		h.Frontend.TrackSources = true
	}
	code, match, err := h.compile(files, false)
	if err != nil {
		return zero, err
	}
	p := b.Wrap(code)
	if e != nil {
		e.program, e.matches = p, match
	}
	return p, nil
}
