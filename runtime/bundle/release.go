package bundle

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Standard filenames for a bytecode release. Use Reader for custom layouts.
const (
	BytecodeFile = "program.ixb"
	ManifestFile = BytecodeFile + ".json"
)

// Release describes a trusted image and its external resources. Tool and
// extension versions record provenance. The image manifest checks the actual
// dependencies, entry points and binding contracts.
type Release struct {
	Image        ixgo2.Manifest    `json:"image"`
	Host         string            `json:"host"`
	Tools        map[string]string `json:"tools"`
	Tags         []string          `json:"buildTags"`
	Extensions   map[string]string `json:"extensions"`
	SourceSHA256 string            `json:"sourceSHA256"`
	APISHA256    string            `json:"apiSHA256"`
	Assets       map[string]string `json:"assets"`
}

// Spec is the release policy shared by a publisher and its players.
// Name identifies the host. Leave Resources nil for a code-only release.
// RequiredTools lists version keys, independent of the source language.
type Spec struct {
	Name          string
	Resources     *Resources
	RequiredTools []string
}

// Loader pairs an ordinary execution with this host's release policy.
// For a custom program type, construct Loader[T] with a Wrap function.
func (s Spec) Loader(host ixgo2.Host) Loader[ixgo2.Execution] {
	return Loader[ixgo2.Execution]{
		Host: host, Spec: s,
		Wrap: func(p *ixgo2.Program) ixgo2.Execution { return ixgo2.Execution{Code: p} },
	}
}

// Validate checks the sidecar metadata without reading files or linking
// code. The expected extension paths come from the target host.
func (s Spec) Validate(m Release, host ixgo2.Host) error {
	return s.validate(m, host, nil)
}

func (s Spec) validate(m Release, host ixgo2.Host, dir fs.FS) error {
	if s.Name == "" || s.Name != m.Host {
		return fmt.Errorf("bundle: release requires host %q, got %q", m.Host, s.Name)
	}
	if !ValidSHA256(m.SourceSHA256) || !ValidSHA256(m.APISHA256) || m.Assets == nil || m.Extensions == nil || m.Tags == nil || m.Tools == nil {
		return errors.New("bundle: incomplete release metadata")
	}
	paths := host.ExtensionPaths()
	if len(m.Extensions) != len(paths) {
		return errors.New("bundle: incompatible release extensions")
	}
	for _, path := range paths {
		if path == "" || m.Extensions[path] == "" {
			return fmt.Errorf("bundle: missing release extension %q", path)
		}
	}
	for _, tool := range s.RequiredTools {
		if m.Tools[tool] == "" {
			return fmt.Errorf("bundle: missing release version for %s", tool)
		}
	}
	if s.Resources != nil {
		if dir != nil {
			return s.Resources.Verify(dir, m.Assets)
		}
		return s.Resources.Validate(m.Assets)
	}
	if len(m.Assets) != 0 {
		return errors.New("bundle: unexpected release assets")
	}
	return nil
}

// Loader links trusted releases without running init. Wrap adapts a linked
// program to the host's public type. All read operations require Wrap.
// A publisher only uses Host and Spec.
type Loader[T any] struct {
	ixgo2.Host
	Spec Spec
	Wrap func(*ixgo2.Program) T
}

// Clone snapshots the configuration for a new session.
func (l Loader[T]) Clone() Loader[T] {
	l.Host = l.Host.Clone()
	l.Spec.RequiredTools = slices.Clone(l.Spec.RequiredTools)
	if r := l.Spec.Resources; r != nil {
		resources := *r
		l.Spec.Resources = &resources
	}
	return l
}

func (l Loader[T]) wrap(code *ixgo2.Program, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	return l.Wrap(code), nil
}

// LoadBytecode accepts a standalone image in the current format.
func (l Loader[T]) LoadBytecode(data []byte) (T, error) {
	if l.Wrap == nil {
		var zero T
		return zero, fs.ErrInvalid
	}
	return l.wrap(l.Host.LoadBytecode(data))
}

// Load checks the sidecar and links the image. The caller must verify the
// resource bytes separately. Use Open to check them in the same operation.
func (l Loader[T]) Load(data, sidecar []byte) (T, error) {
	return l.load(nil, data, sidecar)
}

func (l Loader[T]) load(dir fs.FS, data, sidecar []byte) (T, error) {
	var zero T
	if l.Wrap == nil {
		return zero, fs.ErrInvalid
	}
	var m Release
	if err := json.Unmarshal(sidecar, &m); err != nil {
		return zero, fmt.Errorf("%s: %w", ManifestFile, err)
	}
	if err := l.Spec.validate(m, l.Host, dir); err != nil {
		return zero, err
	}
	return l.wrap(l.Host.Load(data, m.Image))
}

// An unset Load makes Reader reject the configuration before filesystem
// access or a possible source fallback.
func (l Loader[T]) reader() Reader[T] {
	if l.Wrap == nil {
		return Reader[T]{}
	}
	return Reader[T]{Load: l.load}
}

// Open requires the image, sidecar and complete resource set.
func (l Loader[T]) Open(dir fs.FS) (T, error) {
	return l.reader().Open(dir, BytecodeFile, ManifestFile)
}

// OpenProject also accepts a standalone image. It calls source, if supplied,
// only when neither the image nor the sidecar exists.
func (l Loader[T]) OpenProject(dir fs.FS, source func(fs.FS) (T, error)) (T, error) {
	r := l.reader()
	r.LoadBytecode, r.OpenSource = l.LoadBytecode, source
	return r.Open(dir, BytecodeFile, ManifestFile)
}

// LoadFiles consumes the image and sidecar on success, leaving other files
// to the application. A nonempty pin requires the exact sidecar with that
// lowercase SHA-256 digest. Without a pin, a bare image is also accepted.
// As with Load, the caller verifies external resources.
func (l Loader[T]) LoadFiles(files map[string][]byte, pin string) (T, error) {
	var zero T
	if l.Wrap == nil {
		return zero, fs.ErrInvalid
	}
	data, ok := files[BytecodeFile]
	if !ok {
		return zero, fmt.Errorf("bundle: project requires %s", BytecodeFile)
	}
	raw, found := files[ManifestFile]
	var result T
	var err error
	if found {
		if pin != "" && fmt.Sprintf("%x", sha256.Sum256(raw)) != pin {
			return zero, fmt.Errorf("bundle: %s digest mismatch", ManifestFile)
		}
		result, err = l.Load(data, raw)
	} else {
		if pin != "" {
			return zero, fmt.Errorf("bundle: release requires %s", ManifestFile)
		}
		result, err = l.LoadBytecode(data)
	}
	if err == nil {
		delete(files, BytecodeFile)
		delete(files, ManifestFile)
	}
	return result, err
}
