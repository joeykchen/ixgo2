package runtime

import (
	"cmp"
	"fmt"
	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"maps"
	"slices"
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
}

// Inspect links once and describes data without running any script code.
func (h PublicationHost) Inspect(data []byte) (*Program, Manifest, error) {
	var zero Manifest
	if len(h.Entries) == 0 {
		return nil, zero, fmt.Errorf("ixgo2: publication requires at least one entry")
	}
	imports := map[BindingRequirement]bool{}
	p, err := image.LoadWithImports(data, engine.LoadOptions(h.Options), h.Bindings, func(o engine.HostOrigin, kind string) {
		imports[BindingRequirement{o.Name, kind, o.Signature, o.Linked, h.mode(o), h.Contracts[o.Name]}] = true
	})
	if err != nil {
		return nil, zero, err
	}
	code := engine.CodeOf(p)
	if h.Target != "" && h.Target != code.Target {
		return nil, zero, fmt.Errorf("ixgo2: script target %q, expected %q", code.Target, h.Target)
	}
	entries := slices.Clone(h.Entries)
	slices.Sort(entries)
	entries = slices.Compact(entries)
	for _, name := range entries {
		if !p.HasFunction(name) {
			return nil, zero, fmt.Errorf("ixgo2: missing entry %q", name)
		}
	}
	reqs := slices.SortedFunc(maps.Keys(imports), func(a, b BindingRequirement) int {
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
	return p, Manifest{1, bytecode.Version, fmt.Sprintf("%x", code.ImageHeader), code.Target, entries, reqs}, nil
}

func (h PublicationHost) mode(o engine.HostOrigin) string {
	v := h.Bindings[o.Name]
	if pair, ok := v.(engine.LinkBinding); ok {
		v = pair.Default
		if o.Linked {
			v = pair.Target
		}
	}
	switch b := v.(type) {
	case engine.HostSpec:
		switch {
		case b.Async:
			return "async"
		case b.Invoke != nil:
			return "frame"
		case b.Direct:
			return "scalar"
		}
	case engine.FormatBinding:
		return "format"
	case engine.Procedure:
		return "procedure"
	case engine.BuiltinOutput:
		return "print"
	}
	return "native"
}

// Load verifies the entire manifest against this host before returning a program.
// The image checksum detects corruption. Callers remain responsible for trust.
func (h PublicationHost) Load(data []byte, want Manifest) (*Program, error) {
	p, got, err := h.Inspect(data)
	if err != nil {
		return nil, err
	}
	switch {
	case got.Schema != want.Schema:
		return nil, fmt.Errorf("ixgo2: unsupported manifest schema %d", want.Schema)
	case got.Format != want.Format:
		return nil, fmt.Errorf("ixgo2: manifest bytecode format %d, expected %d", want.Format, got.Format)
	case got.ImageID != want.ImageID:
		return nil, fmt.Errorf("ixgo2: manifest image ID mismatch")
	case got.Target != want.Target:
		return nil, fmt.Errorf("ixgo2: manifest target %q, image targets %q", want.Target, got.Target)
	case !slices.Equal(got.Entries, want.Entries):
		return nil, fmt.Errorf("ixgo2: manifest entries %q, expected %q", want.Entries, got.Entries)
	}
	for i, r := range got.Imports {
		if i >= len(want.Imports) || want.Imports[i] != r {
			return nil, fmt.Errorf("ixgo2: manifest binding mismatch for %q", r.Name)
		}
	}
	if len(want.Imports) > len(got.Imports) {
		return nil, fmt.Errorf("ixgo2: unexpected manifest binding %q", want.Imports[len(got.Imports)].Name)
	}
	return p, nil
}
