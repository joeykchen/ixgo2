package runtime

import (
	"errors"
	"maps"
	"slices"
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

// Host links bytecode with a read-only base table and per-link adapters.
// Use NewHost to validate handwritten bindings or a generated NewHost to
// reuse its native table. The zero value loads images without host bindings.
// Configure the fields before use. Concurrent loads require concurrency-safe
// registration functions and native values.
type Host struct {
	options  LoadOptions
	bindings Bindings
	// Target pins the script target, independent of the execution platform.
	Target string
	// Entries overrides DefaultEntries and also applies to bare images.
	Entries []string
	// DefaultEntries derives publication roots without executing the program.
	DefaultEntries func(*Program) []string
	// DefaultContract supplies adapter revisions not set in Contracts.
	DefaultContract func(string) uint64
	Adapters
}

// SharedHost takes ownership of a generated host's trusted native table
// and load options without copying or validating them. Do not edit either
// afterwards. For caller-owned tables use NewHost.
func SharedHost(options LoadOptions, bindings Bindings) Host {
	return Host{options: options, bindings: bindings}
}

// Clone returns an independently editable configuration. The immutable base
// and the functions registered with it remain shared.
func (p Host) Clone() Host {
	p.Entries = slices.Clone(p.Entries)
	p.Adapters = p.Adapters.Clone()
	return p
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

func (p Host) resolve() (linkHost, error) {
	if slices.Contains(p.ExtraPaths, "") {
		return linkHost{}, errors.New("ixgo2: empty extension path")
	}
	h := linkHost{
		Options: p.options, Bindings: p.bindings,
		Entries: p.Entries, Target: p.Target,
		DefaultContract: p.DefaultContract, DefaultEntries: p.DefaultEntries,
	}
	for _, register := range p.Registrations {
		if register == nil {
			return linkHost{}, errors.New("ixgo2: nil binding registration")
		}
	}
	if len(p.Extensions) != 0 || len(p.Registrations) != 0 {
		var err error
		h, err = h.WithExtensions(p.Extensions...)
		if err != nil {
			return linkHost{}, err
		}
		if h.Bindings == nil && len(p.Registrations) != 0 {
			h.Bindings = make(Bindings)
		}
		for _, register := range p.Registrations {
			register(h.Bindings)
		}
	}
	if h.Contracts == nil {
		h.Contracts = p.Contracts
	} else {
		maps.Copy(h.Contracts, p.Contracts)
	}
	return h, nil
}

// Publication pairs a closed bytecode image with the manifest and program
// obtained by linking those exact bytes. Use Linked for plan reports.
type Publication struct {
	Data     []byte
	Manifest Manifest
	Linked   *Program
}

// Publish retains the target's launch functions and links the final bytes
// once, without running initialization. Like MarshalEntryPoints, this is a
// free function so bytecode-only players can omit the image writer.
func Publish(code *Program, target Host) (Publication, error) {
	if code == nil {
		return Publication{}, errors.New("ixgo2: missing program")
	}
	h, err := target.resolve()
	if err != nil {
		return Publication{}, err
	}
	entries := h.Entries
	if len(entries) == 0 && h.DefaultEntries != nil {
		entries = h.DefaultEntries(code)
	}
	if len(entries) == 0 {
		return Publication{}, errMissingEntries
	}
	data, err := MarshalEntryPoints(code, entries...)
	if err != nil {
		return Publication{}, err
	}
	linked, manifest, err := h.Inspect(data)
	if err != nil {
		return Publication{}, err
	}
	return Publication{Data: data, Manifest: manifest, Linked: linked}, nil
}

// Inspect links data without executing it and derives its manifest.
func (p Host) Inspect(data []byte) (*Program, Manifest, error) {
	h, err := p.resolve()
	if err != nil {
		return nil, Manifest{}, err
	}
	return h.Inspect(data)
}

// Load links a trusted image and verifies its manifest.
func (p Host) Load(data []byte, want Manifest) (*Program, error) {
	if err := want.checkHeader(data, p.Target); err != nil {
		return nil, err
	}
	linked, got, err := p.Inspect(data)
	if err != nil {
		return nil, err
	}
	if err := validateManifest(got, want); err != nil {
		return nil, err
	}
	return linked, nil
}

// LoadBytecode links a trusted image without a manifest.
func (p Host) LoadBytecode(data []byte) (*Program, error) {
	h, err := p.resolve()
	if err != nil {
		return nil, err
	}
	return h.LoadBytecode(data)
}
