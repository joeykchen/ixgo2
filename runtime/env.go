package runtime

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

// Env is a reusable snapshot of host registrations and link settings.
// Its zero value is an empty environment. Copies can load images concurrently.
// Host functions, variables and the execution tracker remain shared.
type Env struct {
	options  LoadOptions
	bindings Bindings
}

func (o LoadOptions) clone() LoadOptions {
	o.ScopedExits = slices.Clone(o.ScopedExits)
	return o
}

// NewEnv combines independent sets of bindings. Conflicting symbols, including
// alternate method spellings, fail before any environment is published.
// It validates native call and value adapters and scoped exit rules.
// Checks requiring source declarations or the image run at compile or link time.
func NewEnv(options LoadOptions, sets ...Bindings) (Env, error) {
	return Env{options: options.clone()}.With(sets...)
}

// With installs extensions in a new environment. Neither the receiver nor
// the supplied maps are modified, even on failure.
func (e Env) With(sets ...Bindings) (Env, error) {
	all, err := mergeBindings(e.bindings, sets...)
	if err != nil {
		return Env{}, err
	}
	// addBindings has already normalized every explicit method. Validate
	// scoped rules without publishing any of their implicit bindings.
	if len(e.options.ScopedExits) != 0 {
		if _, _, err := engine.ScopedBindings(engine.LoadOptions(e.options), all, nil); err != nil {
			return Env{}, err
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
		if _, ok := raw.(DirectMethod); ok {
			key = hostabi.MethodName(key)
		}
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
	// Only a failed group needs a second pass. Preserve the priority of
	// duplicate spellings over invalid values and conflicts with the host.
	if failure != nil {
		if err := hostabi.CheckMethods[DirectMethod](group, nil); err != nil {
			return err
		}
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

// Snapshot returns independent, editable copies for compiler or publication settings.
func (e Env) Snapshot() (LoadOptions, Bindings) {
	return e.options.clone(), e.bindings.Clone()
}

// LoadBytecode links a trusted image using this environment.
func (e Env) LoadBytecode(data []byte) (*Program, error) {
	return e.options.LoadBytecode(data, e.bindings)
}
