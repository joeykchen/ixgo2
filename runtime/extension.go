package runtime

import (
	"fmt"
	"iter"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// ExtensionSpec is the runtime half of a generated extension. Bindings should
// return a fresh map so each publication host remains independently editable.
// Contracts and scoped exits are optional and are copied into the host when
// present.
type ExtensionSpec struct {
	PackagePath string
	Bindings    func() Bindings
	Contracts   iter.Seq2[string, uint64]
	ScopedExits func(Bindings) []ScopedExit
}

// WithExtensions returns a publication host with checked extension bindings,
// contracts and scoped exits. The receiver and every supplied map remain
// unchanged, including when a later extension conflicts. Each package
// path can be registered once, whether in one batch or across calls.
func (h PublicationHost) WithExtensions(specs ...ExtensionSpec) (PublicationHost, error) {
	base, err := engine.CloneBindings(h.Bindings, true)
	if err != nil {
		return PublicationHost{}, fmt.Errorf("ixgo2: %w", err)
	}
	out := h
	out.Options = h.Options.clone()
	out.Entries = slices.Clone(h.Entries)
	out.Bindings = base
	out.Contracts = maps.Clone(h.Contracts)
	out.packages = make(map[string]bool, len(h.packages)+len(specs))
	maps.Copy(out.packages, h.packages)
	for _, spec := range specs {
		path := spec.PackagePath
		if path == "" {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension is missing package path")
		}
		if _, bound := out.Bindings[path]; bound || out.packages[path] {
			return PublicationHost{}, fmt.Errorf("ixgo2: package %q already registered", path)
		}
		if spec.Bindings == nil {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension %q has no bindings", path)
		}
		bindings := spec.Bindings()
		out.packages[path] = true
		if out.Bindings == nil {
			out.Bindings = make(Bindings, len(bindings))
		}
		if err := addBindings(out.Bindings, bindings); err != nil {
			return PublicationHost{}, fmt.Errorf("ixgo2: extension %q: %w", path, err)
		}
		if spec.Contracts != nil {
			for name, revision := range spec.Contracts {
				if out.Contracts == nil {
					out.Contracts = make(map[string]uint64)
				}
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
	out.Contracts, err = out.methodContracts(methodSet{bindings: out.Bindings}, out.Contracts)
	if err != nil {
		return PublicationHost{}, err
	}
	return out, nil
}
