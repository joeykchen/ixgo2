package runtime

import (
	"fmt"
	"iter"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// Adapters describes the additions to a generated host. Generated extensions
// are installed before handwritten registrations and contract overrides.
// The zero value keeps the base host unchanged.
type Adapters struct {
	Extensions    []ExtensionSpec
	ExtraPaths    []string // Package paths of handwritten adapters.
	Registrations []func(Bindings)
	Contracts     map[string]uint64
}

// Clone snapshots the registration lists and revisions, without calling any
// user code. Functions and the native state they capture remain shared.
func (a Adapters) Clone() Adapters {
	a.Extensions = slices.Clone(a.Extensions)
	a.ExtraPaths = slices.Clone(a.ExtraPaths)
	a.Registrations = slices.Clone(a.Registrations)
	a.Contracts = maps.Clone(a.Contracts)
	return a
}

// ExtensionPaths returns the sorted, unique package paths for a release.
// A handwritten adapter can override a generated extension at the same path.
func (a Adapters) ExtensionPaths() []string {
	paths := slices.Clone(a.ExtraPaths)
	for _, spec := range a.Extensions {
		paths = append(paths, spec.PackagePath)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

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

// prepare runs once on a value copy of the host. Ordinary links share all
// immutable inputs. Extensions and callbacks can only edit private tables.
func (h *Host) prepare() error {
	if slices.Contains(h.ExtraPaths, "") {
		return fmt.Errorf("ixgo2: empty extension path")
	}
	if len(h.Extensions) == 0 && len(h.Registrations) == 0 {
		return nil
	}
	for _, register := range h.Registrations {
		if register == nil {
			return fmt.Errorf("ixgo2: nil binding registration")
		}
	}
	table, err := engine.CloneBindings(h.bindings, true)
	if err != nil {
		return fmt.Errorf("ixgo2: %w", err)
	}
	h.bindings = table
	h.options.ScopedExits = slices.Clip(h.options.ScopedExits)
	var contracts map[string]uint64
	packages := make(map[string]bool, len(h.Extensions))
	for _, spec := range h.Extensions {
		path := spec.PackagePath
		if path == "" {
			return fmt.Errorf("ixgo2: extension is missing package path")
		}
		if _, bound := h.bindings[path]; bound || packages[path] {
			return fmt.Errorf("ixgo2: package %q already registered", path)
		}
		if spec.Bindings == nil {
			return fmt.Errorf("ixgo2: extension %q has no bindings", path)
		}
		bindings := spec.Bindings()
		packages[path] = true
		if h.bindings == nil {
			h.bindings = make(Bindings, len(bindings))
		}
		if err := addBindings(h.bindings, bindings); err != nil {
			return fmt.Errorf("ixgo2: extension %q: %w", path, err)
		}
		if spec.Contracts != nil {
			if contracts == nil {
				contracts = make(map[string]uint64)
			}
			if err := spec.addContracts(contracts, h.DefaultContract); err != nil {
				return err
			}
		}
		if spec.ScopedExits != nil {
			h.options.ScopedExits = append(h.options.ScopedExits, spec.ScopedExits(h.bindings)...)
		}
	}

	if contracts != nil {
		if err := checkContracts(h.bindings, contracts); err != nil {
			return err
		}
		maps.Copy(contracts, h.Contracts)
		h.Contracts = contracts
	}
	if h.bindings == nil && len(h.Registrations) > 0 {
		h.bindings = make(Bindings)
	}
	for _, register := range h.Registrations {
		register(h.bindings)
	}
	return nil
}

// Keep the iterator's escaping return value off the path for links without
// contract tables, including hosts with only handwritten registrations.
func (s ExtensionSpec) addContracts(dst map[string]uint64, defaultContract func(string) uint64) error {
	for name, revision := range s.Contracts {
		previous, ok := dst[name]
		if !ok && defaultContract != nil {
			previous = defaultContract(name)
			ok = previous != 0
		}
		if ok && previous != revision {
			return fmt.Errorf("ixgo2: extension %q conflicts on contract %q", s.PackagePath, name)
		}
		dst[name] = revision
	}
	return nil
}
