//go:build go1.27

// Package json runs registered codecs under the same VM budget as the
// caller. The imported jsontext package is its script implementation.
package json

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"reflect"

	"github.com/joeykchen/ixgo2/stdlib/json/internal/bridge"
	"github.com/joeykchen/ixgo2/stdlib/json/internal/options"
)

type Options = *options.Option
type Marshalers = codec[jsontext.Encoder]
type Unmarshalers = codec[jsontext.Decoder]

// The option carries the script closure, never a native callback into the VM.
// Search backwards because the last option for each direction wins.
type codec[S any] struct {
	apply func(*S, any) (bool, error)
}

func lookup[S any](opts []Options) *codec[S] {
	for i := len(opts) - 1; i >= 0; i-- {
		if o := opts[i]; o != nil {
			if f, ok := o.Codec.(*codec[S]); ok {
				return f
			}
		}
	}
	return nil
}

type indexed interface {
	StackIndex(int) (jsontext.Kind, int64)
}

func bind[S, T any](fn func(*S, T) error) *codec[S] {
	return &codec[S]{apply: func(stream *S, v any) (bool, error) {
		x, ok := v.(T)
		if !ok {
			return false, nil
		}
		cursor := any(stream).(indexed)
		_, before := cursor.StackIndex(0)
		if err := fn(stream, x); err != nil {
			return true, err
		}
		_, after := cursor.StackIndex(0)
		if after != before+1 {
			return true, errors.New("json: callback must process exactly one JSON value")
		}
		return true, nil
	}}
}

func WithMarshalers(m *Marshalers) Options     { return &options.Option{Codec: m} }
func WithUnmarshalers(u *Unmarshalers) Options { return &options.Option{Codec: u} }

func MarshalToFunc[T any](fn func(*jsontext.Encoder, T) error) *Marshalers       { return bind(fn) }
func UnmarshalFromFunc[T any](fn func(*jsontext.Decoder, T) error) *Unmarshalers { return bind(fn) }

func MarshalFunc[T any](fn func(T) ([]byte, error)) *Marshalers {
	return MarshalToFunc(func(e *jsontext.Encoder, v T) error {
		b, err := fn(v)
		if err != nil {
			return err
		}
		return e.WriteValue(jsontext.Value(b))
	})
}

func UnmarshalFunc[T any](fn func([]byte, T) error) *Unmarshalers {
	return UnmarshalFromFunc(func(d *jsontext.Decoder, v T) error {
		b, err := d.ReadValue()
		if err != nil {
			return err
		}
		return fn([]byte(b), v)
	})
}

func Marshal(in any, opts ...Options) ([]byte, error) {
	var b bytes.Buffer
	enc := jsontext.NewEncoder(&b, opts...)
	if err := MarshalEncode(enc, in, opts...); err != nil {
		return nil, err
	}
	// The encoder validates the value and terminates it with a newline.
	raw := b.Bytes()
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("json: incomplete value")
	}
	return raw[:len(raw)-1], nil
}

func MarshalEncode(e *jsontext.Encoder, in any, opts ...Options) error {
	m := lookup[jsontext.Encoder](opts)
	v := reflect.ValueOf(in)
	// Pointer codecs may also be selected for an unaddressable value.
	// Give them a private copy so the caller's original is not mutated.
	if m != nil && v.IsValid() && v.Type().Kind() != reflect.Pointer {
		p := reflect.New(v.Type())
		p.Elem().Set(v)
		v = p
	}
	for v.IsValid() {
		ptr := v.Type().Kind() == reflect.Pointer
		if ptr && v.IsNil() {
			return e.WriteValue([]byte("null"))
		}
		if m == nil {
			break
		}
		if ok, err := m.apply(e, v.Interface()); ok {
			return err
		}
		if !ptr {
			break
		}
		v = v.Elem()
	}
	b, err := bridge.Marshal(in, options.Native(opts))
	if err != nil {
		return err
	}
	return e.WriteValue(b)
}

func Unmarshal(b []byte, out any, opts ...Options) error {
	d := jsontext.NewDecoder(bytes.NewReader(b), opts...)
	if err := UnmarshalDecode(d, out, opts...); err != nil {
		return err
	}
	_, err := d.ReadValue()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("json: unexpected value")
}

func UnmarshalDecode(d *jsontext.Decoder, out any, opts ...Options) error {
	v := reflect.ValueOf(out)
	if !v.IsValid() || v.Type().Kind() != reflect.Pointer || v.IsNil() {
		return errors.New("json: destination must be a non-nil pointer")
	}
	if u := lookup[jsontext.Decoder](opts); u != nil {
		if ok, err := u.apply(d, out); ok {
			return err
		}
	}
	raw, err := d.ReadValue()
	if err != nil {
		return err
	}
	return bridge.Unmarshal([]byte(raw), out, options.Native(opts))
}
