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

// PublicationHost describes the consumer's binding table and required entry set.
// Contracts supplies explicit per-symbol adapter revisions. Zero masks a default.
// Give handwritten adapters a new revision when their argument semantics change.
// Target optionally pins the script target, independent of the execution platform.
type PublicationHost struct {
	Options   LoadOptions
	Bindings  Bindings
	Contracts map[string]uint64
	Entries   []string
	Target    string
	// DefaultContract resolves a symbol omitted from Contracts. A generated
	// host looks up its sorted table without building a map.
	// It is called at most once per imported name during an inspection.
	DefaultContract func(string) uint64
	// DefaultEntries derives publication roots from the linked program when
	// Entries is empty. It must not run the program or trust a manifest.
	DefaultEntries func(*Program) []string
	packages       map[string]bool // Package paths reserved by WithExtensions.
}

// Contract returns the effective revision for name. An explicit zero
// revision masks the default just like any other override.
func (h PublicationHost) Contract(name string) uint64 {
	if rev, ok := h.Contracts[name]; ok {
		return rev
	}
	// Only direct methods have interchangeable receiver spellings. Leave
	// all other names, including those passed to DefaultContract, intact.
	methods := methodSet{bindings: h.Bindings}
	if path, _ := host.SplitMethod(name); path == "" || methods.literal(name) {
		return h.revision(name)
	}
	canonical := host.MethodName(name)
	if name == canonical && len(h.Contracts) == 0 {
		return h.revision(name)
	}
	methods.aliases = make(map[string]bool)
	if host.CheckMethods[DirectMethod](h.Bindings, methods.aliases) == nil && methods.has(canonical) {
		if contracts, err := h.methodContracts(methods, nil); err == nil {
			h.Contracts, name = contracts, canonical
		}
	}
	return h.revision(name)
}

func (h PublicationHost) revision(name string) uint64 {
	if rev, ok := h.Contracts[name]; ok || h.DefaultContract == nil {
		return rev
	}
	return h.DefaultContract(name)
}

// A raw host needs only the canonical names of alternate spellings.
// Composition and linking already have normalized bindings.
type methodSet struct {
	bindings Bindings
	aliases  map[string]bool
}

func (m methodSet) has(name string) bool {
	_, direct := m.bindings[name].(DirectMethod)
	return direct || m.aliases[name]
}

// A binding of another kind owns its literal spelling.
func (m methodSet) literal(name string) bool {
	v, bound := m.bindings[name]
	_, direct := v.(DirectMethod)
	return bound && !direct
}

func (m methodSet) key(name string) string {
	if canonical := host.MethodName(name); canonical != name && !m.literal(name) && m.has(canonical) {
		return canonical
	}
	return name
}

// A composed host already owns its contract table. Other callers pass nil
// to make a private copy only when an alternate spelling needs rewriting.
func (h PublicationHost) methodContracts(resolved methodSet, out map[string]uint64) (map[string]uint64, error) {
	for key, rev := range h.Contracts {
		name := resolved.key(key)
		if name == key {
			continue
		}
		if out == nil {
			out = maps.Clone(h.Contracts)
		}
		if other, ok := out[name]; ok && other != rev {
			return nil, fmt.Errorf("ixgo2: conflicting method contracts for %q", name)
		}
		out[name] = rev
		delete(out, key)
	}
	if out == nil {
		return h.Contracts, nil
	}
	return out, nil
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
func (h PublicationHost) manifestImports(imports map[BindingRequirement]struct{}, resolved Bindings) []BindingRequirement {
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
			reqs[i].Contract = h.revision(req.Name)
		}
	}
	return reqs
}

func publicationManifest(code *engine.Code, entries []string, imports []BindingRequirement) Manifest {
	return Manifest{
		Schema: 2, Format: bytecode.HeaderVersion(code.ImageHeader[:]), ImageID: imageID(code),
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
	imports := make(map[BindingRequirement]struct{})
	p, resolved, err := image.LoadWithImports(data, engine.LoadOptions(h.Options), h.Bindings, func(o engine.HostOrigin, kind string) {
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
	h.Contracts, err = h.methodContracts(methodSet{bindings: resolved}, nil)
	if err != nil {
		return nil, zero, err
	}
	reqs := h.manifestImports(imports, resolved)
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
