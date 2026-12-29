package xgo

import (
	"fmt"
	"go/token"
	"maps"
	"slices"

	"github.com/goplus/mod/modfile"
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

// ProjectExtensions selects matching source options and player extensions.
// The two lists are independent snapshots of the selection. They retain
// the supplied callbacks. Pass opts... directly to a builder or publisher.
// An empty selection reuses its default host. Otherwise a single option
// installs all class imports and bindings atomically.
func ProjectExtensions(filename string, extensions ...ProjectExtension) ([]Option, []ixgo2.ExtensionSpec, error) {
	if len(extensions) == 0 {
		return nil, nil, nil
	}
	source := make([]ExtensionSpec, len(extensions))
	player := make([]ixgo2.ExtensionSpec, len(extensions))
	paths, names := make(map[string]bool), make(map[string]bool)
	for i, e := range extensions {
		s := e.Source
		path := s.PackagePath
		if err := s.check(filename); err != nil {
			return nil, nil, err
		}
		if e.Runtime.PackagePath != path || e.Runtime.Bindings == nil {
			return nil, nil, fmt.Errorf("xgo: incomplete or mismatched project extension %q", path)
		}
		if paths[path] {
			return nil, nil, fmt.Errorf("xgo: duplicate extension %q", path)
		}
		paths[path] = true
		// Only a batch can collide with itself. Applying the option still
		// checks imports from the selected project.
		if filename != "" && len(extensions) > 1 {
			name := s.Alias
			if name == "" {
				name = typecheck.DeclarationName(s.Declarations)
			}
			if name != "" && names[name] {
				return nil, nil, fmt.Errorf("xgo: duplicate class import %q", name)
			}
			names[name] = true
		}
		source[i], player[i] = s, e.Runtime
	}
	return []Option{extensionOption(filename, source)}, player, nil
}

func (s ExtensionSpec) check(filename string) error {
	if s.PackagePath == "" {
		return fmt.Errorf("xgo: extension is missing package path")
	}
	if s.Bindings == nil {
		return fmt.Errorf("xgo: extension %q has no bindings", s.PackagePath)
	}
	if s.Alias != "" && (filename == "" || s.Alias == "_" || !token.IsIdentifier(s.Alias)) {
		return fmt.Errorf("xgo: invalid class import %q for %q", s.Alias, filename)
	}
	return nil
}

// WithExtensions installs packages and their implicit class imports atomically.
// The project owning filename and its work classes see each package under its
// declared name or As alias. Use an empty filename for explicit imports only.
func WithExtensions(filename string, specs ...ExtensionSpec) Option {
	return extensionOption(filename, slices.Clone(specs))
}

// Prepare the list once. Each application resolves it against its own
// project after installing every declaration and before creating bindings.
func extensionOption(filename string, specs []ExtensionSpec) Option {
	if len(specs) == 0 {
		// No project-specific values need to escape in the default case.
		return func(h *Host) error { return h.RegisterExtensions() }
	}
	var imports []modfile.Import
	if filename != "" {
		imports = make([]modfile.Import, len(specs))
		for i, spec := range specs {
			imports[i] = modfile.Import{Path: spec.PackagePath, Name: spec.Alias}
		}
	}
	return func(h *Host) error { return h.register(filename, specs, imports) }
}

// RegisterExtensions installs packages for explicit import. Checks cover
// declarations, source directories and bindings without invoking importers.
// A conflict leaves the host unchanged. Use WithExtensions for class imports.
func (h *Host) RegisterExtensions(specs ...ExtensionSpec) error {
	return h.register("", specs, nil)
}

func (h *Host) register(filename string, specs []ExtensionSpec, imports []modfile.Import) error {
	if h == nil {
		return fmt.Errorf("xgo: nil host")
	}
	if len(specs) == 0 {
		return nil
	}
	next := *h
	next.Frontend.Declarations = cloneForAppend(h.Frontend.Declarations, len(specs))
	for _, s := range specs {
		if err := s.check(filename); err != nil {
			return err
		}
		path := s.PackagePath
		_, declared := next.Frontend.Declarations[path]
		_, directory := h.Frontend.SourceDirs[path]
		_, bound := h.Bindings[path]
		if declared || directory || bound {
			return fmt.Errorf("xgo: package %q already registered", path)
		}
		next.Frontend.Declarations[path] = s.Declarations
	}
	if err := next.Frontend.AddClassImports(filename, imports...); err != nil {
		return err
	}
	for i, spec := range specs {
		bindings, err := next.extensionBindings(spec)
		if err != nil {
			return err
		}
		if i == 0 {
			next.Bindings = cloneForAppend(h.Bindings, len(bindings))
		}
		maps.Copy(next.Bindings, bindings)
	}
	if err := host.CheckMethods[ixgo2.DirectMethod](next.Bindings); err != nil {
		return fmt.Errorf("xgo: %w", err)
	}
	*h = next
	return nil
}

func (h *Host) extensionBindings(spec ExtensionSpec) (ixgo2.Bindings, error) {
	path := spec.PackagePath
	if _, bound := h.Bindings[path]; bound {
		return nil, fmt.Errorf("xgo: package %q already registered", path)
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
	h.Frontend.Declarations = cloneForAppend(h.Frontend.Declarations, 1)
	h.Bindings = cloneForAppend(h.Bindings, len(bindings))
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
