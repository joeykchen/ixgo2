package runtime

import (
	"fmt"
	"maps"
	"slices"
)

// ExtensionSpec is the runtime half of a generated extension. Bindings should
// return a fresh map so each publication host remains independently editable.
// Contracts and scoped exits are optional and are copied into the host when
// present.
type ExtensionSpec struct {
	PackagePath string
	Bindings    func() Bindings
	Contracts   func() map[string]string
	ScopedExits func(Bindings) []ScopedExit
}

// WithExtensions returns a publication host with checked extension bindings,
// contracts and scoped exits. The receiver and every supplied map remain
// unchanged, including when a later extension conflicts.
func (h PublicationHost) WithExtensions(specs ...ExtensionSpec) (PublicationHost, error) {
	out := h
	out.Options = h.Options.clone()
	out.Entries = slices.Clone(h.Entries)
	out.Bindings = h.Bindings.Clone()
	out.Contracts = maps.Clone(h.Contracts)
	packages := make(map[string]bool, len(specs))
	for _, spec := range specs {
		path := spec.PackagePath
		if path == "" {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension is missing package path")
		}
		if _, bound := out.Bindings[path]; bound || packages[path] {
			return PublicationHost{}, fmt.Errorf("ixgo2: package %q already registered", path)
		}
		packages[path] = true
		if spec.Bindings == nil {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension %q has no bindings", path)
		}
		bindings := spec.Bindings()
		if out.Bindings == nil {
			out.Bindings = make(Bindings, len(bindings))
		}
		if err := addBindings(out.Bindings, bindings); err != nil {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension %q: %w", path, err)
		}
		if spec.Contracts != nil {
			contracts := spec.Contracts()
			if out.Contracts == nil && len(contracts) != 0 {
				out.Contracts = make(map[string]string, len(contracts))
			}
			for name, revision := range contracts {
				if previous, ok := out.Contracts[name]; ok && previous != revision {
					return PublicationHost{}, fmt.Errorf("ixgo2: extension %q conflicts on contract %q", path, name)
				}
				out.Contracts[name] = revision
			}
		}
		if spec.ScopedExits != nil {
			out.Options.ScopedExits = append(out.Options.ScopedExits, spec.ScopedExits(out.Bindings)...)
		}
	}
	return out, nil
}
