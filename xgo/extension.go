package xgo

import (
	"fmt"
	"maps"

	"github.com/joeykchen/ixgo2/internal/host"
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

// RegisterClassExtension installs a generated extension and its implicit
// import together. The import applies to the project owning filename and
// its work classes. Other files can import the extension explicitly.
func (h *Host) RegisterClassExtension(filename, alias string, spec ExtensionSpec) error {
	if h == nil {
		return fmt.Errorf("xgo: nil host")
	}
	next := *h
	// Resolve an omitted alias using the newly installed declarations.
	if err := next.RegisterExtensions(spec); err != nil {
		return err
	}
	if err := next.Frontend.AddClassImport(filename, alias, spec.PackagePath); err != nil {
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
	var err error
	next.Bindings, err = host.NormalizeMethods[ixgo2.DirectMethod](h.Bindings)
	if err != nil {
		return err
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
	bindings, err := host.NormalizeMethods[ixgo2.DirectMethod](spec.Bindings())
	if err != nil {
		return nil, fmt.Errorf("xgo: package %q: %w", path, err)
	}
	// Report the same conflict on every run without sorting the extension.
	var first string
	var conflict bool
	for key := range bindings {
		if _, exists := h.Bindings[key]; exists && (!conflict || key < first) {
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
	decls := make(map[string]string, len(h.Frontend.Declarations)+packages)
	maps.Copy(decls, h.Frontend.Declarations)
	h.Frontend.Declarations = decls
	merged := make(ixgo2.Bindings, len(h.Bindings)+symbols)
	maps.Copy(merged, h.Bindings)
	h.Bindings = merged
}

func (h *Host) addPackage(path, declarations string, bindings ixgo2.Bindings) {
	h.Frontend.Declarations[path] = declarations
	maps.Copy(h.Bindings, bindings)
}
