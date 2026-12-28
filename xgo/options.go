package xgo

import (
	"errors"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Option configures a private host before file discovery. Use
// WithExtensions for generated packages or an Option for custom setup.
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
