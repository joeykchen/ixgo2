package xgo

import (
	"errors"
	"io/fs"
	"slices"
	"sync"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Builder compiles entry files for a framework. NewHost supplies a private
// default host, created on first use and shared across builds. Options run
// on an isolated copy before file discovery. Check validates the supplied
// files even when an editor can reuse a previous build.
// Wrap adapts the result without running the program. Only Open, Compile
// and editor builds need it. ReadFiles, Publish and Write leave it unused.
//
// A panic from NewHost propagates to the caller. Subsequent builds return
// an error without retrying NewHost.
//
// Set the fields before first use. Do not copy a Builder after first use.
type Builder[T any] struct {
	NewHost func() Host
	Check   func(map[string][]byte) error
	Wrap    func(*ixgo2.Program) T

	once  sync.Once
	ready bool
	base  Host
}

func (b *Builder[T]) host(opts []Option) (*Host, error) {
	if b == nil || b.NewHost == nil {
		return nil, errors.New("xgo: builder requires NewHost")
	}
	// Once also completes on panic. A zero Host is a valid result.
	b.once.Do(func() {
		b.base = b.NewHost()
		b.ready = true
	})
	if !b.ready {
		return nil, errNewHostFailed
	}
	if len(opts) == 0 {
		return &b.base, nil
	}
	return b.base.With(opts...)
}

// ReadFiles selects entry files using the default host.
func (b *Builder[T]) ReadFiles(dir fs.FS) (map[string][]byte, error) {
	_, files, err := b.read(dir, "", nil)
	return files, err
}

// Select platform-specific files against the same configured host that
// will compile them. A player target applies to this build only.
func (b *Builder[T]) read(dir fs.FS, platform string, opts []Option) (Host, map[string][]byte, error) {
	if dir == nil {
		return Host{}, nil, fs.ErrInvalid
	}
	target, err := buildcfg.ParseTarget(platform)
	if err != nil {
		return Host{}, nil, err
	}
	configured, err := b.host(opts)
	if err != nil {
		return Host{}, nil, err
	}
	h := *configured
	if platform != "" {
		h.Options.Target, err = h.resolveTarget(target)
		if err != nil {
			return Host{}, nil, err
		}
	}
	files, err := h.ReadFiles(dir)
	return h, files, err
}

// Open selects and compiles entry files using the same configured host.
// Use Host.CompileFS to resolve imports from the local module.
func (b *Builder[T]) Open(dir fs.FS, opts ...Option) (T, error) {
	var zero T
	if b == nil || b.Wrap == nil {
		return zero, errMissingWrap
	}
	h, files, err := b.read(dir, "", opts)
	if err != nil {
		return zero, err
	}
	return b.wrap(h, files, nil)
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

// Matches reports whether files select the same sources as the last successful
// build. It does not run Builder.Check.
func (e *Editor[T]) Matches(files map[string][]byte) bool {
	return e.matches != nil && e.matches(files)
}

// Compile reuses the wrapped program across asset-only edits. Even a failed
// edit evicts the old program. No instance state is cached by the editor.
func (e *Editor[T]) Compile(files map[string][]byte) (T, error) {
	var zero T
	if e.Matches(files) {
		// Evict on error or panic without saving an extra copy of T on every hit.
		checked := false
		defer func() {
			if !checked {
				e.program, e.matches = zero, nil
			}
		}()
		if err := e.builder.check(files); err != nil {
			return zero, err
		}
		checked = true
		return e.program, nil
	}
	e.program, e.matches = zero, nil
	if e.builder == nil {
		return zero, errors.New("xgo: editor requires Builder.NewEditor")
	}
	return e.builder.build(files, e.opts, e)
}

var (
	errNewHostFailed = errors.New("xgo: builder NewHost did not complete")
	errMissingWrap   = errors.New("xgo: builder requires Wrap to return a program")
)

func (b *Builder[T]) build(files map[string][]byte, opts []Option, e *Editor[T]) (T, error) {
	var zero T
	if b == nil || b.Wrap == nil {
		return zero, errMissingWrap
	}
	h, err := b.host(opts)
	if err != nil {
		return zero, err
	}
	return b.wrap(*h, files, e)
}

func (b *Builder[T]) wrap(h Host, files map[string][]byte, e *Editor[T]) (T, error) {
	code, match, err := b.compile(h, files, e != nil)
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

func (b *Builder[T]) check(files map[string][]byte) error {
	if b.Check != nil {
		return b.Check(files)
	}
	return nil
}

func (b *Builder[T]) compile(h Host, files map[string][]byte, track bool) (*ixgo2.Program, func(map[string][]byte) bool, error) {
	if err := b.check(files); err != nil {
		return nil, nil, err
	}
	if track {
		h.Frontend.TrackSources = true
	}
	return h.compile(files, false)
}
