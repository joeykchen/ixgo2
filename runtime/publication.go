package runtime

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/host"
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
	// DefaultEntries derives publication roots from the linked program when
	// Entries is empty. It must not run the program or trust a manifest.
	DefaultEntries func(*Program) []string
	// WithExtensions also reserves package paths without fingerprint bindings.
	packages map[string]bool
}

// Contract returns the effective revision for name. An explicit empty
// revision masks the default just like any other override. Direct methods
// accept the same alternate spellings as Bindings. Inspect rejects conflicting
// revisions for the same method.
func (h PublicationHost) Contract(name string) string {
	if revision, ok := h.Contracts[name]; ok {
		return revision
	}
	// A caller may construct or edit the tables directly. Inspect resolves
	// aliases just once for the entire manifest.
	switch h.Bindings[name].(type) {
	case nil, DirectMethod:
		if len(h.Contracts) != 0 || host.MethodName(name) != name {
			if err := h.normalizeMethods(); err != nil {
				return ""
			}
			name = host.MethodKey[DirectMethod](h.Bindings, name)
		}
	}
	return h.contract(name)
}

func (h PublicationHost) contract(name string) string {
	if revision, ok := h.Contracts[name]; ok || h.DefaultContract == nil {
		return revision
	}
	return h.DefaultContract(name)
}

// Use the same keys as the linker even for a hand-built PublicationHost.
// The caller's maps remain borrowed until an alias needs rewriting.
func (h *PublicationHost) normalizeMethods() error {
	bindings, err := host.NormalizeMethods[DirectMethod](h.Bindings)
	if err != nil {
		return err
	}
	h.Bindings = bindings
	return h.normalizeContracts()
}

func (h *PublicationHost) normalizeContracts() error {
	var contracts map[string]string
	for name, rev := range h.Contracts {
		key := host.MethodKey[DirectMethod](h.Bindings, name)
		if key == name {
			continue
		}
		if contracts == nil {
			contracts = maps.Clone(h.Contracts)
		}
		if err := addContract(contracts, key, rev); err != nil {
			return fmt.Errorf("%w (also spelled %q)", err, name)
		}
		delete(contracts, name)
	}
	if contracts != nil {
		h.Contracts = contracts
	}
	return nil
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
	return slices.SortedFunc(maps.Keys(r), compareBindingRequirements)
}

func compareBindingRequirements(a, b BindingRequirement) int {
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

func (h PublicationHost) checkProgram(p *Program, entries []string) error {
	code := engine.CodeOf(p)
	if h.Target != "" && h.Target != code.Target {
		return fmt.Errorf("ixgo2: script target %q, expected %q", code.Target, h.Target)
	}
	for _, name := range entries {
		if !p.HasFunction(name) {
			return fmt.Errorf("ixgo2: missing entry %q", name)
		}
	}
	return nil
}

// LoadBytecode links a trusted image without a manifest. It checks the host's
// target and any explicitly required entries without building contract tables.
// For an image published with a manifest, use Load instead.
func (h PublicationHost) LoadBytecode(data []byte) (*Program, error) {
	p, err := h.Options.LoadBytecode(data, h.Bindings)
	if err != nil {
		return nil, err
	}
	if err := h.checkProgram(p, h.Entries); err != nil {
		return nil, err
	}
	return p, nil
}

// RunBytecode loads a trusted, manifest-free image and runs it once.
func (h PublicationHost) RunBytecode(data []byte) (int, error) {
	p, err := h.LoadBytecode(data)
	if err != nil {
		return 2, err
	}
	return p.RunMain()
}

var errMissingEntries = errors.New("ixgo2: publication requires at least one entry")

// Inspect links once and describes data without running any script code.
func (h PublicationHost) Inspect(data []byte) (*Program, Manifest, error) {
	var zero Manifest
	entries := h.Entries
	if len(entries) == 0 && h.DefaultEntries == nil {
		return nil, zero, errMissingEntries
	}
	if err := h.normalizeMethods(); err != nil {
		return nil, zero, err
	}
	imports := publicationRequirements{}
	p, err := image.LoadWithImports(data, engine.LoadOptions(h.Options), h.Bindings, func(o engine.HostOrigin, kind string) {
		imports.add(o, kind, h.Bindings, h.contract)
	})
	if err != nil {
		return nil, zero, err
	}
	if len(entries) == 0 {
		entries = h.DefaultEntries(p)
		if len(entries) == 0 {
			return nil, zero, errMissingEntries
		}
	}
	entries = publicationEntries(entries)
	if err := h.checkProgram(p, entries); err != nil {
		return nil, zero, err
	}
	reqs := imports.sorted()
	return p, publicationManifest(engine.CodeOf(p), entries, reqs), nil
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
