package xgo

import (
	"errors"
	"go/token"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Option configures a private host before file discovery. A checked
// registration emitted by ixgo2gen can be used directly as an option.
type Option func(*Host) error

// With applies options in order to an independent copy. The returned pointer
// is the one seen by the options, including any source hooks they install.
func (h Host) With(opts ...Option) (*Host, error) {
	next := h.Clone()
	for _, opt := range opts {
		if opt == nil {
			return nil, errors.New("xgo: nil host option")
		}
		if err := opt(&next); err != nil {
			return nil, err
		}
	}
	return &next, nil
}

// WithRegistration adapts an unchecked host registration. Prefer passing
// a generated RegisterChecked directly when it is available.
func WithRegistration(register func(*Host)) Option {
	return func(h *Host) error {
		if register == nil {
			return errors.New("xgo: nil host registration")
		}
		register(h)
		return nil
	}
}

// ForClass installs the extension and its implicit import together. Leave
// name empty to use the package name from the generated declarations.
func (spec ExtensionSpec) ForClass(filename, name string) Option {
	return func(h *Host) error {
		return h.RegisterClassExtension(filename, name, spec)
	}
}

// WithBindings adapts a registration for native implementations.
func WithBindings(register func(ixgo2.Bindings)) Option {
	return func(h *Host) error {
		if register == nil {
			return errors.New("xgo: nil binding registration")
		}
		if h.Bindings == nil {
			h.Bindings = make(ixgo2.Bindings)
		}
		register(h.Bindings)
		return nil
	}
}

// WithClassImport makes a registered package visible to a project's classes.
// Register may change the class lookup. Validate its arguments before calling
// it, then resolve the project with the new configuration. A registration
// or import error leaves the caller's host unchanged.
func WithClassImport(filename, name, path string, register Option) Option {
	return func(h *Host) error {
		if path == "" || name != "" && !token.IsIdentifier(name) {
			return errors.New("xgo: expected a package path and an optional import name")
		}
		if register == nil {
			return errors.New("xgo: nil class registration")
		}
		if h == nil {
			return errors.New("xgo: nil host")
		}
		// A source hook can retain h. Keep that pointer stable on success.
		before := *h
		*h = h.Clone()
		committed := false
		defer func() {
			if !committed {
				*h = before
			}
		}()
		if err := register(h); err != nil {
			return err
		}
		if err := h.Frontend.AddClassImport(filename, name, path); err != nil {
			return err
		}
		committed = true
		return nil
	}
}
