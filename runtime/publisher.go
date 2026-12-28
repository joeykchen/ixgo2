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

// Publisher shares a generated host's read-only bindings across publications.
// Each inspection or load applies Adapters to private tables.
type Publisher struct {
	base    *PublicationHost
	Entries []string
	Adapters
}

// NewPublisher takes ownership of a host. Do not edit its tables afterwards.
// A generated runtime provides a NewPublisher that shares its base lazily.
func NewPublisher(base PublicationHost) Publisher {
	return Publisher{base: &base}
}

// Clone returns an independently editable configuration. The immutable base
// and the functions registered with it remain shared.
func (p Publisher) Clone() Publisher {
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

func (p Publisher) host() (PublicationHost, error) {
	if p.base == nil {
		return PublicationHost{}, errors.New("ixgo2: missing publication host")
	}
	if slices.Contains(p.ExtraPaths, "") {
		return PublicationHost{}, errors.New("ixgo2: empty extension path")
	}
	h := *p.base
	if p.Entries != nil {
		h.Entries = p.Entries
	}
	for _, register := range p.Registrations {
		if register == nil {
			return PublicationHost{}, errors.New("ixgo2: nil binding registration")
		}
	}
	if len(p.Extensions) != 0 || len(p.Registrations) != 0 {
		var err error
		h, err = h.WithExtensions(p.Extensions...)
		if err != nil {
			return PublicationHost{}, err
		}
		if h.Bindings == nil && len(p.Registrations) != 0 {
			h.Bindings = make(Bindings)
		}
		for _, register := range p.Registrations {
			register(h.Bindings)
		}
	} else if p.Contracts != nil {
		h.Contracts = maps.Clone(h.Contracts)
	}
	if p.Contracts != nil {
		if h.Contracts == nil {
			h.Contracts = maps.Clone(p.Contracts)
		} else {
			maps.Copy(h.Contracts, p.Contracts)
		}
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
func Publish(code *Program, target Publisher) (Publication, error) {
	if code == nil {
		return Publication{}, errors.New("ixgo2: missing program")
	}
	h, err := target.host()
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
func (p Publisher) Inspect(data []byte) (*Program, Manifest, error) {
	h, err := p.host()
	if err != nil {
		return nil, Manifest{}, err
	}
	return h.Inspect(data)
}

// Load links a trusted image and verifies its manifest.
func (p Publisher) Load(data []byte, want Manifest) (*Program, error) {
	if err := want.checkHeader(data, p.base); err != nil {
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
func (p Publisher) LoadBytecode(data []byte) (*Program, error) {
	h, err := p.host()
	if err != nil {
		return nil, err
	}
	return h.LoadBytecode(data)
}
