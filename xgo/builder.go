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
	code, err := b.open(dir, nil, opts)
	if err != nil {
		var zero T
		return zero, err
	}
	return b.Wrap(code), nil
}

// Publication links the exact image produced from the selected entry files.
// The SHA-256 digests cover those files and the API archive before source
// hooks run. Dependencies and native implementations are outside their scope.
type Publication struct {
	ixgo2.Publication
	SourceSHA256 string
	APISHA256    string
}

// Publish reads the same entry files as Open and checks the result against
// target. It does not call Wrap, run initializers or write any files.
// A failed build or link returns an empty publication.
func Publish[T any](b *Builder[T], dir fs.FS, target ixgo2.Host, opts ...Option) (Publication, error) {
	var result Publication
	code, err := b.open(dir, &result, opts)
	if err != nil {
		return Publication{}, err
	}
	result.Publication, err = ixgo2.Publish(code, target)
	if err != nil {
		return Publication{}, err
	}
	return result, nil
}

func (b *Builder[T]) open(dir fs.FS, inputs *Publication, opts []Option) (*ixgo2.Program, error) {
	if dir == nil {
		return nil, fs.ErrInvalid
	}
	h, err := b.host(opts)
	if err != nil {
		return nil, err
	}
	files, err := h.ReadFiles(dir)
	if err != nil {
		return nil, err
	}
	if inputs != nil {
		hash := sha256.New()
		for _, name := range slices.Sorted(maps.Keys(files)) {
			fmt.Fprintf(hash, "%q %x\n", name, sha256.Sum256(files[name]))
		}
		inputs.SourceSHA256 = fmt.Sprintf("%x", hash.Sum(nil))
		inputs.APISHA256 = fmt.Sprintf("%x", sha256.Sum256(h.Frontend.API))
	}
	p, _, err := b.compile(*h, files, false)
	return p, err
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
	code, match, err := b.compile(*h, files, e != nil)
	if err != nil {
		var zero T
		return zero, err
	}
	p := b.Wrap(code)
	if e != nil {
		e.program, e.matches = p, match
	}
	return p, nil
}

func (b *Builder[T]) compile(h Host, files map[string][]byte, track bool) (*ixgo2.Program, func(map[string][]byte) bool, error) {
	if b.Check != nil {
		if err := b.Check(files); err != nil {
			return nil, nil, err
		}
	}
	if track {
		h.Frontend.TrackSources = true
	}
	return h.compile(files, false)
}
