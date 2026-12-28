package runtime

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

func (o LoadOptions) clone() LoadOptions {
	o.ScopedExits = slices.Clone(o.ScopedExits)
	return o
}

// NewHost combines independent sets of bindings. It rejects duplicate symbols
// and malformed method keys before publishing the environment.
// It validates native call and value adapters and scoped exit rules.
// Checks requiring source declarations or the image run at compile or link time.
func NewHost(options LoadOptions, sets ...Bindings) (Host, error) {
	return Host{options: options.clone()}.With(sets...)
}

// With adds checked base bindings before the host adapters are applied. Neither the receiver nor
// the supplied maps are modified, even on failure.
func (e Host) With(sets ...Bindings) (Host, error) {
	all, err := mergeBindings(e.bindings, sets...)
	if err != nil {
		return Host{}, err
	}
	// addBindings has checked the explicit methods. Validate
	// scoped rules without publishing any of their implicit bindings.
	if len(e.options.ScopedExits) != 0 {
		if _, _, err := engine.ScopedBindings(engine.LoadOptions(e.options), all, nil); err != nil {
			return Host{}, err
		}
	}
	e.bindings = all
	return e, nil
}

func mergeBindings(base Bindings, sets ...Bindings) (Bindings, error) {
	size := len(base)
	for _, group := range sets {
		size += len(group)
	}
	all := make(Bindings, size)
	maps.Copy(all, base)
	for _, group := range sets {
		if err := addBindings(all, group); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// Each key is independent and dst stays private until the batch succeeds.
// Report the first error in lexical order without sorting every valid group.
func addBindings(dst, group Bindings) error {
	var first string
	var failure error
	for key, raw := range group {
		if failure != nil && key >= first {
			continue
		}
		value, err := prepareBinding(key, raw, dst)
		if err != nil {
			first, failure = key, err
			continue
		}
		dst[key] = value
	}
	return failure
}

func prepareBinding(key string, value any, all Bindings) (any, error) {
	if key == "" || value == nil {
		return nil, fmt.Errorf("ixgo2: invalid binding %q", key)
	}
	if _, ok := all[key]; ok {
		return nil, fmt.Errorf("ixgo2: duplicate binding %q", key)
	}
	switch v := value.(type) {
	case DirectMethod:
		return v, hostabi.CheckMethod(key)
	case SourcePackage:
		return maps.Clone(v), nil
	case NativeRecord:
		return v.Clone(), nil
	case NativeHandle:
		return v.Clone(), nil
	case hostabi.ValueType:
		return v.Clone(), v.Validate(key)
	case HostSpec, Procedure, engine.InstanceBinding:
		_, err := engine.BindNative(key, v)
		return v, err
	}
	return value, nil
}

// Snapshot returns editable inputs for a compiler. It applies pending
// adapters once and never exposes the shared base table.
func (h Host) Snapshot() (LoadOptions, Bindings, error) {
	cfg, err := h.resolve()
	if err != nil {
		return LoadOptions{}, nil, err
	}
	if err := cfg.checkContracts(); err != nil {
		return LoadOptions{}, nil, err
	}
	bindings, err := engine.CloneBindings(cfg.Bindings, true)
	if err != nil {
		return LoadOptions{}, nil, fmt.Errorf("ixgo2: %w", err)
	}
	return cfg.Options.clone(), bindings, nil
}
