package xgo

import (
	"fmt"
	"maps"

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
}

// ProjectExtension pairs the build and player halves emitted by
// ixgo2gen ext -runtime. Use ExtensionSpec alone for a source-only preview.
type ProjectExtension struct {
	Source  ExtensionSpec
	Runtime ixgo2.ExtensionSpec
	Alias   string
}

// As changes the implicit class import without changing the package path.
func (e ProjectExtension) As(name string) ProjectExtension {
	e.Alias = name
	return e
}

// ProjectExtensions derives an atomic source option and the corresponding
// publication bindings from one list. The results own independent slices.
// Applying the option reports mismatched paths or missing implementations.
func ProjectExtensions(filename string, extensions ...ProjectExtension) (Option, []ixgo2.ExtensionSpec) {
	source := make([]ExtensionSpec, len(extensions))
	names := make([]string, len(extensions))
	player := make([]ixgo2.ExtensionSpec, len(extensions))
	for i, e := range extensions {
		path := e.Source.PackagePath
		if path == "" || e.Runtime.PackagePath != path || e.Runtime.Bindings == nil || e.Source.Bindings == nil {
			err := fmt.Errorf("xgo: incomplete or mismatched project extension %q", path)
			return func(*Host) error { return err }, nil
		}
		source[i], names[i], player[i] = e.Source, e.Alias, e.Runtime
	}
	return func(h *Host) error {
		return h.registerClassExtensions(filename, names, source)
	}, player
}

// RegisterClassExtension installs a generated extension and its implicit
// import together. The import applies to the project owning filename and
// its work classes. Other files can import the extension explicitly.
func (h *Host) RegisterClassExtension(filename, alias string, spec ExtensionSpec) error {
	return h.registerClassExtensions(filename, []string{alias}, []ExtensionSpec{spec})
}

func (h *Host) registerClassExtensions(filename string, names []string, specs []ExtensionSpec) error {
	if h == nil {
		return fmt.Errorf("xgo: nil host")
	}
	next := *h
	for i, spec := range specs {
		alias := names[i]
		if alias == "" {
			alias = typecheck.DeclarationName(spec.Declarations)
		}
		if err := next.Frontend.AddClassImport(filename, alias, spec.PackagePath); err != nil {
			return err
		}
	}
	if err := next.RegisterExtensions(specs...); err != nil {
		return err
	}
	*h = next
	return nil
}

// RegisterExtensions installs checked extensions atomically. If any package
// or binding conflicts, the receiver is left unchanged. Existing package
// contents and options are shared. Use Clone before editing them directly.
func (h *Host) RegisterExtensions(specs ...ExtensionSpec) error {
	if h == nil {
		return fmt.Errorf("xgo: nil host")
	}
	if len(specs) == 0 {
		return nil
	}
	next := *h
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
	if err := host.CheckMethods[ixgo2.DirectMethod](next.Bindings, nil); err != nil {
		return fmt.Errorf("xgo: %w", err)
	}
	*h = next
	return nil
}

// RegisterExtensions installs checked extensions atomically on h.
func RegisterExtensions(h *Host, specs ...ExtensionSpec) error {
	return h.RegisterExtensions(specs...)
}

// AddPackageChecked adds a package only if its import path and every
// binding key are free. It checks explicit declarations, source directories
// and bindings without invoking importers or opening archives.
// A conflict leaves the host unchanged.
func (h *Host) AddPackageChecked(path, declarations string, bindings ixgo2.Bindings) error {
	return h.RegisterExtensions(ExtensionSpec{
		PackagePath: path, Declarations: declarations,
		Bindings: func() ixgo2.Bindings { return bindings },
	})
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
