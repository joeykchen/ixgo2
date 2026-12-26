package runtime

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
)

// BindingRequirement records one way in which a trusted image uses a host symbol.
type BindingRequirement struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	Linked    bool   `json:"linked,omitempty"`
	Mode      string `json:"mode"`
	Contract  string `json:"contract,omitempty"`
}

// Manifest identifies a trusted image and the host requirements of its entry points.
// An application can embed this value in its own JSON release manifest.
type Manifest struct {
	Schema  int                  `json:"schema"`
	Format  int                  `json:"format"`
	ImageID string               `json:"imageID"`
	Target  string               `json:"target"`
	Entries []string             `json:"entries"`
	Imports []BindingRequirement `json:"imports"`
}

// PublicationHost describes the consumer's binding table and required entry set.
// Contracts supplies per-symbol adapter revisions (e.g. generated BindingContracts).
// Give handwritten adapters a new revision when their argument semantics change.
// Target optionally pins the script target, independent of the execution platform.
type PublicationHost struct {
	Options   LoadOptions
	Bindings  Bindings
	Contracts map[string]string
	Entries   []string
	Target    string
	// DefaultContract resolves a symbol omitted from Contracts. A generated
	// host uses it to defer building its read-only table until inspection.
	DefaultContract func(string) string
}

// Contract returns the effective revision for name. An explicit empty
// revision masks the default just like any other override.
func (h PublicationHost) Contract(name string) string {
	if revision, ok := h.Contracts[name]; ok || h.DefaultContract == nil {
		return revision
	}
	return h.DefaultContract(name)
}

func publicationEntries(entries []string) []string {
	entries = slices.Clone(entries)
	slices.Sort(entries)
	return slices.Compact(entries)
}

type publicationRequirements map[BindingRequirement]struct{}

func (r publicationRequirements) add(origin engine.HostOrigin, kind string, bindings Bindings, contract func(string) string) {
	r[BindingRequirement{
		Name: origin.Name, Kind: kind, Signature: origin.Signature, Linked: origin.Linked,
		Mode: origin.BindingMode(bindings), Contract: contract(origin.Name),
	}] = struct{}{}
}

func (r publicationRequirements) sorted() []BindingRequirement {
	reqs := make([]BindingRequirement, 0, len(r))
	for req := range r {
		reqs = append(reqs, req)
	}
	slices.SortFunc(reqs, func(a, b BindingRequirement) int {
		if v := cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Signature, b.Signature)); v != 0 {
			return v
		}
		if a.Linked == b.Linked {
			return 0
		}
		if a.Linked {
			return 1
		}
		return -1
	})
	return reqs
}

func publicationManifest(code *engine.Code, entries []string, imports []BindingRequirement) Manifest {
	return Manifest{
		Schema: 1, Format: bytecode.Version, ImageID: imageID(code),
		Target: code.Target, Entries: entries, Imports: imports,
	}
}

func validateManifest(got, want Manifest) error {
	switch {
	case got.Schema != want.Schema:
		return fmt.Errorf("ixgo2: unsupported manifest schema %d", want.Schema)
	case got.Format != want.Format:
		return fmt.Errorf("ixgo2: manifest bytecode format %d, expected %d", want.Format, got.Format)
	case got.ImageID != want.ImageID:
		return fmt.Errorf("ixgo2: manifest image ID mismatch")
	case got.Target != want.Target:
		return fmt.Errorf("ixgo2: manifest target %q, image targets %q", want.Target, got.Target)
	case !slices.Equal(got.Entries, want.Entries):
		return fmt.Errorf("ixgo2: manifest entries %q, expected %q", want.Entries, got.Entries)
	}
	for i, req := range got.Imports {
		if i >= len(want.Imports) || want.Imports[i] != req {
			return fmt.Errorf("ixgo2: manifest binding mismatch for %q", req.Name)
		}
	}
	if len(want.Imports) > len(got.Imports) {
		return fmt.Errorf("ixgo2: unexpected manifest binding %q", want.Imports[len(got.Imports)].Name)
	}
	return nil
}

func validatePublicationEntries(p *Program, target string, names []string) (*engine.Code, []string, error) {
	code := engine.CodeOf(p)
	if target != "" && target != code.Target {
		return nil, nil, fmt.Errorf("ixgo2: script target %q, expected %q", code.Target, target)
	}
	entries := publicationEntries(names)
	for _, name := range entries {
		if !p.HasFunction(name) {
			return nil, nil, fmt.Errorf("ixgo2: missing entry %q", name)
		}
	}
	return code, entries, nil
}

// Inspect links once and describes data without running any script code.
func (h PublicationHost) Inspect(data []byte) (*Program, Manifest, error) {
	var zero Manifest
	if len(h.Entries) == 0 {
		return nil, zero, fmt.Errorf("ixgo2: publication requires at least one entry")
	}
	imports := publicationRequirements{}
	p, err := image.LoadWithImports(data, engine.LoadOptions(h.Options), h.Bindings, func(o engine.HostOrigin, kind string) {
		imports.add(o, kind, h.Bindings, h.Contract)
	})
	if err != nil {
		return nil, zero, err
	}
	code, entries, err := validatePublicationEntries(p, h.Target, h.Entries)
	if err != nil {
		return nil, zero, err
	}
	reqs := imports.sorted()
	return p, publicationManifest(code, entries, reqs), nil
}

// Load verifies the entire manifest against this host before returning a program.
// The image checksum detects corruption. Callers remain responsible for trust.
func (h PublicationHost) Load(data []byte, want Manifest) (*Program, error) {
	p, got, err := h.Inspect(data)
	if err != nil {
		return nil, err
	}
	if err := validateManifest(got, want); err != nil {
		return nil, err
	}
	return p, nil
}
