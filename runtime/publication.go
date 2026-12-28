package runtime

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/host"
)

// BindingRequirement records one way in which a trusted image uses a host symbol.
// JSON quotes 64-bit revisions so JavaScript can forward them exactly.
type BindingRequirement struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	Linked    bool   `json:"linked,omitempty"`
	Mode      string `json:"mode"`
	Contract  uint64 `json:"contract,omitempty,string"`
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

// contract returns the effective revision for name. An explicit zero
// revision masks the default just like any other override.
func (h Host) contract(name string) uint64 {
	if rev, ok := h.Contracts[name]; ok || h.DefaultContract == nil {
		return rev
	}
	return h.DefaultContract(name)
}

// Contracts use literal keys. Reject malformed receiver syntax instead of
// silently falling back to the default revision. Non-methods own their names.
func checkContracts(bindings Bindings, contracts map[string]uint64) error {
	for key := range contracts {
		if _, bound := bindings[key]; !bound && strings.Contains(key, ").") {
			if _, ok := host.MethodReceiver(key); !ok {
				return fmt.Errorf("ixgo2: invalid method contract %q", key)
			}
		}
	}
	return nil
}

func publicationEntries(entries []string) []string {
	entries = slices.Clone(entries)
	slices.Sort(entries)
	return slices.Compact(entries)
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

// The import set already contains each distinct use exactly once. Preserve
// nil for an empty manifest and group contracts by name in the final order.
func (h Host) manifestImports(imports map[BindingRequirement]struct{}, resolved Bindings) []BindingRequirement {
	if len(imports) == 0 {
		return nil
	}
	reqs := make([]BindingRequirement, 0, len(imports))
	for req := range imports {
		origin := engine.HostOrigin{Name: req.Name, Linked: req.Linked}
		req.Mode = origin.BindingMode(resolved)
		reqs = append(reqs, req)
	}
	slices.SortFunc(reqs, compareBindingRequirements)
	for i, req := range reqs {
		if i > 0 && req.Name == reqs[i-1].Name {
			reqs[i].Contract = reqs[i-1].Contract
		} else {
			reqs[i].Contract = h.contract(req.Name)
		}
	}
	return reqs
}

const manifestSchema = 1

var errImageID = errors.New("ixgo2: manifest image ID mismatch")

func publicationManifest(code *engine.Code, entries []string, imports []BindingRequirement) Manifest {
	return Manifest{
		Schema: manifestSchema, Format: bytecode.Version, ImageID: bytecode.ImageID(code.ImageHeader[:]),
		Target: code.Target, Entries: entries, Imports: imports,
	}
}

// Check the sidecar before calling host registrations or decoding the body.
func (m Manifest) checkHeader(data []byte, target string) error {
	switch {
	case m.Schema != manifestSchema:
		return fmt.Errorf("ixgo2: unsupported manifest schema %d", m.Schema)
	case m.Format != bytecode.Version:
		return fmt.Errorf("ixgo2: manifest bytecode format %d, expected %d", m.Format, bytecode.Version)
	case m.ImageID == "" || m.ImageID != bytecode.ImageID(data):
		return errImageID
	case target != "" && target != m.Target:
		return fmt.Errorf("ixgo2: manifest target %q, expected %q", m.Target, target)
	}
	return nil
}

func validateManifest(got, want Manifest) error {
	switch {
	case got.ImageID != want.ImageID:
		return errImageID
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

func (h Host) checkProgram(p *Program, entries []string) error {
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
func (h Host) LoadBytecode(data []byte) (*Program, error) {
	if err := h.prepare(); err != nil {
		return nil, err
	}
	p, err := h.options.LoadBytecode(data, h.bindings)
	if err != nil {
		return nil, err
	}
	if err := h.checkProgram(p, h.Entries); err != nil {
		return nil, err
	}
	return p, nil
}

// RunBytecode loads a trusted, manifest-free image and runs it once.
func (h Host) RunBytecode(data []byte) (int, error) {
	p, err := h.LoadBytecode(data)
	if err != nil {
		return 2, err
	}
	return p.RunMain()
}

var errMissingEntries = errors.New("ixgo2: publication requires at least one entry")

// Inspect links once and describes data without running any script code.
func (h Host) Inspect(data []byte) (*Program, Manifest, error) {
	if len(h.Entries) == 0 && h.DefaultEntries == nil {
		return nil, Manifest{}, errMissingEntries
	}
	if err := h.prepare(); err != nil {
		return nil, Manifest{}, err
	}
	return h.inspect(data)
}

// inspect links a prepared host exactly once. Derive defaults from the
// linked image even when the publisher also consulted the source program.
func (h Host) inspect(data []byte) (*Program, Manifest, error) {
	var zero Manifest
	entries := h.Entries
	imports := make(map[BindingRequirement]struct{})
	p, resolved, err := image.LoadWithImports(data, engine.LoadOptions(h.options), h.bindings, func(o engine.HostOrigin, kind string) {
		imports[BindingRequirement{Name: o.Name, Kind: kind, Signature: o.Signature, Linked: o.Linked}] = struct{}{}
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
	if err := checkContracts(h.bindings, h.Contracts); err != nil {
		return nil, zero, err
	}
	reqs := h.manifestImports(imports, resolved)
	return p, publicationManifest(engine.CodeOf(p), entries, reqs), nil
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
func Publish(code *Program, h Host) (Publication, error) {
	if code == nil {
		return Publication{}, errors.New("ixgo2: missing program")
	}
	entries := h.Entries
	if len(entries) == 0 && h.DefaultEntries != nil {
		entries = h.DefaultEntries(code)
	}
	if len(entries) == 0 {
		return Publication{}, errMissingEntries
	}
	if err := h.checkProgram(code, entries); err != nil {
		return Publication{}, err
	}
	if err := h.prepare(); err != nil {
		return Publication{}, err
	}
	data, err := MarshalEntryPoints(code, entries...)
	if err != nil {
		return Publication{}, err
	}
	linked, manifest, err := h.inspect(data)
	if err != nil {
		return Publication{}, err
	}
	return Publication{Data: data, Manifest: manifest, Linked: linked}, nil
}

// Load links a trusted image and verifies its manifest.
func (h Host) Load(data []byte, want Manifest) (*Program, error) {
	if err := want.checkHeader(data, h.Target); err != nil {
		return nil, err
	}
	linked, got, err := h.Inspect(data)
	if err != nil {
		return nil, err
	}
	if err := validateManifest(got, want); err != nil {
		return nil, err
	}
	return linked, nil
}
