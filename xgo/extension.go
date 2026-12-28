package xgo

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/typecheck"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// ExtensionSpec describes one generated XGo extension. Bindings should
// return a fresh map so a host can register the same extension independently.
// PackagePath and Declarations are the values emitted by ixgo2gen.
type ExtensionSpec struct {
	PackagePath  string
	Declarations string
	Bindings     func() ixgo2.Bindings
	Alias        string // Optional implicit name for a class import.
}

// As selects an implicit class import name. It leaves the package path intact.
func (s ExtensionSpec) As(name string) ExtensionSpec {
	s.Alias = name
	return s
}

// ProjectExtension pairs the build and player halves emitted by
// ixgo2gen ext -runtime. Use ExtensionSpec alone for a source-only preview.
type ProjectExtension struct {
	Source  ExtensionSpec
	Runtime ixgo2.ExtensionSpec
}

// As changes the implicit class import without changing the package path.
func (e ProjectExtension) As(name string) ProjectExtension {
	e.Source = e.Source.As(name)
	return e
}

// ProjectExtensions derives an atomic source option and the corresponding
// publication bindings from one list. The results own independent slices.
// Applying the option reports mismatched paths or missing implementations.
func ProjectExtensions(filename string, extensions ...ProjectExtension) (Option, []ixgo2.ExtensionSpec) {
	source := make([]ExtensionSpec, len(extensions))
	player := make([]ixgo2.ExtensionSpec, len(extensions))
	for i, e := range extensions {
		path := e.Source.PackagePath
		if path == "" || e.Runtime.PackagePath != path || e.Runtime.Bindings == nil || e.Source.Bindings == nil {
			err := fmt.Errorf("xgo: incomplete or mismatched project extension %q", path)
			return func(*Host) error { return err }, nil
		}
		source[i], player[i] = e.Source, e.Runtime
	}
	return extensionOption(filename, source), player
}

// WithExtensions installs packages and their implicit class imports atomically.
// The project owning filename and its work classes see each package under its
// declared name or As alias. Use an empty filename for explicit imports only.
func WithExtensions(filename string, specs ...ExtensionSpec) Option {
	return extensionOption(filename, slices.Clone(specs))
}

func extensionOption(filename string, specs []ExtensionSpec) Option {
	return func(h *Host) error { return h.register(filename, specs) }
}

// RegisterExtensions installs packages for explicit import. Checks cover
// declarations, source directories and bindings without invoking importers.
// A conflict leaves the host unchanged. Use WithExtensions for class imports.
func (h *Host) RegisterExtensions(specs ...ExtensionSpec) error {
	return h.register("", specs)
}

func (h *Host) register(filename string, specs []ExtensionSpec) error {
	if h == nil {
		return fmt.Errorf("xgo: nil host")
	}
	if len(specs) == 0 {
		return nil
	}
	next := *h
	if filename != "" {
		for _, s := range specs {
			name := s.Alias
			if name == "" {
				name = typecheck.DeclarationName(s.Declarations)
			}
			if err := next.Frontend.AddClassImport(filename, name, s.PackagePath); err != nil {
				return err
			}
		}
	}
	for i, spec := range specs {
		bindings, err := next.extensionBindings(spec)
		if err != nil {
			return err
		}
		if i == 0 {
			next.copyPackages(len(specs), len(bindings))
		}
		next.addPackage(spec.PackagePath, spec.Declarations, bindings)
	}
	if err := host.CheckMethods[ixgo2.DirectMethod](next.Bindings); err != nil {
		return fmt.Errorf("xgo: %w", err)
	}
	*h = next
	return nil
}

func (h *Host) extensionBindings(spec ExtensionSpec) (ixgo2.Bindings, error) {
	path := spec.PackagePath
	if path == "" {
		return nil, fmt.Errorf("xgo: extension is missing package path")
	}
	_, declared := h.Frontend.Declarations[path]
	_, directory := h.Frontend.SourceDirs[path]
	_, bound := h.Bindings[path]
	if declared || directory || bound {
		return nil, fmt.Errorf("xgo: package %q already registered", path)
	}
	if spec.Bindings == nil {
		return nil, fmt.Errorf("xgo: extension %q has no bindings", path)
	}
	bindings := spec.Bindings()
	// Check the smaller table before copying the host. The first conflict
	// in lexical order is independent of the direction of the lookup.
	keys, other := bindings, h.Bindings
	if len(other) < len(keys) {
		keys, other = other, keys
	}
	var first string
	var conflict bool
	for key := range keys {
		if _, exists := other[key]; exists && (!conflict || key < first) {
			first, conflict = key, true
		}
	}
	if conflict {
		return nil, fmt.Errorf("xgo: package %q conflicts with existing binding %q", path, first)
	}
	return bindings, nil
}

// AddPackage installs Go declarations for XGo type checking and the
// corresponding interpreter bindings. A SourcePackage in bindings supplies
// the implementation and may contain additional private helpers.
// The host gets new maps so installing an extension on a copy is isolated.
func (h *Host) AddPackage(path, declarations string, bindings ixgo2.Bindings) {
	h.copyPackages(1, len(bindings))
	h.addPackage(path, declarations, bindings)
}

func (h *Host) copyPackages(packages, symbols int) {
	h.Frontend.Declarations = cloneForAppend(h.Frontend.Declarations, packages)
	h.Bindings = cloneForAppend(h.Bindings, symbols)
}

func (h *Host) addPackage(path, declarations string, bindings ixgo2.Bindings) {
	h.Frontend.Declarations[path] = declarations
	maps.Copy(h.Bindings, bindings)
}

func cloneForAppend[M ~map[string]V, V any](base M, extra int) M {
	// Reserve space for single-group maps (up to eight keys) and large
	// additions. Cloning a larger base avoids rehashing every existing key.
	if len(base) > max(8, extra) {
		return maps.Clone(base)
	}
	out := make(M, len(base)+extra)
	maps.Copy(out, base)
	return out
}
