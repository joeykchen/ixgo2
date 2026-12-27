package runtime

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/host"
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
// unchanged, including when a later extension conflicts. Each package path
// may be installed only once, including across successive calls.
func (h PublicationHost) WithExtensions(specs ...ExtensionSpec) (PublicationHost, error) {
	base, err := host.NormalizeMethods[DirectMethod](h.Bindings)
	if err != nil {
		return PublicationHost{}, err
	}
	out := h
	out.Options = h.Options.clone()
	out.Entries = slices.Clone(h.Entries)
	out.Bindings = Bindings(base).Clone()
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
		out.packages[path] = true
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
				if err := addContract(out.Contracts, name, revision); err != nil {
					return PublicationHost{}, fmt.Errorf("ixgo2: extension %q: %w", path, err)
				}
			}
		}
		if spec.ScopedExits != nil {
			out.Options.ScopedExits = append(out.Options.ScopedExits, spec.ScopedExits(out.Bindings)...)
		}
	}
	if err := out.normalizeContracts(); err != nil {
		return PublicationHost{}, err
	}
	return out, nil
}

func addContract(contracts map[string]string, name, revision string) error {
	if previous, ok := contracts[name]; ok && previous != revision {
		return fmt.Errorf("ixgo2: conflicting contract %q", name)
	}
	contracts[name] = revision
	return nil
}
