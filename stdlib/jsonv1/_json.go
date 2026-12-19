// Package json dispatches script methods on the caller's VM stack.
package json

import (
	"bytes"
	"errors"
	"io"
	"reflect"

	"github.com/joeykchen/ixgo2/stdlib/jsonv1/bridge"
)

type Marshaler interface{ MarshalJSON() ([]byte, error) }
type Unmarshaler interface{ UnmarshalJSON([]byte) error }
type textMarshaler interface{ MarshalText() ([]byte, error) }
type textUnmarshaler interface{ UnmarshalText([]byte) error }

func Valid(b []byte) bool { return bridge.Valid(b) }

type Number string

func (n Number) String() string            { return string(n) }
func (n Number) Float64() (float64, error) { return bridge.Float64(string(n)) }
func (n Number) Int64() (int64, error)     { return bridge.Int64(string(n)) }

type RawMessage []byte

func (m RawMessage) MarshalJSON() ([]byte, error) {
	if m == nil {
		return []byte("null"), nil
	}
	return m, nil
}

func (m *RawMessage) UnmarshalJSON(b []byte) error {
	if m == nil {
		return errors.New("json.RawMessage: UnmarshalJSON on nil pointer")
	}
	*m = append((*m)[:0], b...)
	return nil
}

func Compact(dst *bytes.Buffer, src []byte) error {
	b, err := bridge.Compact(src)
	dst.Write(b)
	return err
}

func Indent(dst *bytes.Buffer, src []byte, prefix, indent string) error {
	b, err := bridge.Indent(src, prefix, indent)
	dst.Write(b)
	return err
}

func HTMLEscape(dst *bytes.Buffer, src []byte) {
	dst.Write(bridge.HTMLEscape(src))
}

// Preserve the distinction between text and already-encoded JSON. The
// native encoder owns HTML escaping, including SetEscapeHTML(false).
func encode(v any) (any, error) {
	if m, ok := v.(Marshaler); ok {
		b, err := m.MarshalJSON()
		return b, err
	}
	if m, ok := v.(textMarshaler); ok {
		b, err := m.MarshalText()
		return string(b), err
	}
	return nil, nil
}

func Marshal(v any) ([]byte, error) { return marshal(v, nil) }

func MarshalIndent(v any, prefix, indent string) ([]byte, error) {
	b, err := Marshal(v)
	if err != nil {
		return nil, err
	}
	return bridge.Indent(b, prefix, indent)
}

func marshal(v any, stream *Encoder) ([]byte, error) {
	if !canEncode(v) {
		converted, err := collection(v)
		if err != nil {
			return nil, err
		}
		v = converted
	}
	if stream == nil {
		return bridge.Marshal(v, encode)
	}
	return bridge.Encode(v, encode, stream.prefix, stream.indent, stream.escape)
}

func canEncode(v any) bool {
	_, json := v.(Marshaler)
	_, text := v.(textMarshaler)
	return json || text
}

// Slice elements are addressable even when the slice is passed by value.
// Map keys use the text protocol, independently of value marshaling.
func collection(v any) (any, error) {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Slice:
		if r.Len() == 0 || r.Index(0).Kind() == reflect.Ptr || r.Index(0).Kind() == reflect.Interface || !canEncode(r.Index(0).Addr().Interface()) {
			return v, nil
		}
		out := make([]any, r.Len())
		for j := range out {
			out[j] = r.Index(j).Addr().Interface()
		}
		return out, nil
	case reflect.Map:
		if r.Len() == 0 || r.Type().Key().Kind() == reflect.String {
			return v, nil
		}
		var out map[string]any
		it := r.MapRange()
		for it.Next() {
			m, ok := it.Key().Interface().(textMarshaler)
			if !ok {
				return v, nil
			}
			b, e := m.MarshalText()
			if e != nil {
				return nil, e
			}
			if out == nil {
				out = make(map[string]any, r.Len())
			}
			out[string(b)] = it.Value().Interface()
		}
		return out, nil
	}
	return v, nil
}

type decodeOptions struct{ strict, numbers bool }

var (
	anyType     = reflect.TypeOf((*any)(nil)).Elem()
	jsonDecoder = reflect.TypeOf((*Unmarshaler)(nil)).Elem()
	textDecoder = reflect.TypeOf((*textUnmarshaler)(nil)).Elem()
)

func collectionType(t reflect.Type) bool {
	return t.Kind() == reflect.Array || t.Kind() == reflect.Slice || t.Kind() == reflect.Map && t.Key() == reflect.TypeOf("")
}

// Decode only subtrees with custom methods or dynamic containers on
// the VM. The native decoder owns ordinary values and field selection.
func needsDecoder(t reflect.Type, path []reflect.Type) bool {
	if t == anyType {
		return true
	}
	if t.PkgPath() != "" {
		p := reflect.PointerTo(t)
		if p.Implements(jsonDecoder) || p.Implements(textDecoder) {
			return true
		}
		for _, seen := range path {
			if seen == t {
				return false
			}
		}
		path = append(path, t)
	}
	if collectionType(t) {
		return needsDecoder(t.Elem(), path)
	}
	if t.Kind() == reflect.Struct {
		for i := 0; i < t.NumField(); i++ {
			if needsDecoder(t.Field(i).Type, path) {
				return true
			}
		}
	}
	return false
}

// Walk the stream in input order, including duplicate object keys.
func (o decodeOptions) items(data []byte, v reflect.Value) error {
	d := NewDecoder(bytes.NewReader(data))
	d.decodeOptions = o
	start, err := d.Token()
	if err != nil {
		return err
	}
	t := v.Type()
	if start == nil {
		if v.Kind() != reflect.Array {
			v.Set(reflect.Zero(t))
		}
		return nil
	}
	if v.Kind() == reflect.Map {
		if v.IsNil() {
			v.Set(reflect.MakeMap(t))
		}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			e := reflect.New(t.Elem())
			if err = d.Decode(e.Interface()); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(key), e.Elem())
		}
		return nil
	}
	i := 0
	for d.More() {
		if i == v.Len() {
			if v.Kind() == reflect.Array {
				return nil
			}
			v.Set(reflect.Append(v, reflect.Zero(t.Elem())))
		}
		if err := d.Decode(v.Index(i).Addr().Interface()); err != nil {
			return err
		}
		i++
	}
	if v.Kind() == reflect.Slice {
		if i == 0 {
			v.Set(reflect.MakeSlice(t, 0, 0))
		} else if i < v.Len() {
			v.Set(v.Slice(0, i))
		}
	} else {
		for ; i < v.Len(); i++ {
			v.Index(i).Set(reflect.Zero(t.Elem()))
		}
	}
	return nil
}

func Unmarshal(data []byte, v any) error { return (decodeOptions{}).decode(data, v) }

func (o decodeOptions) decode(data []byte, v any) error {
	if m, ok := v.(Unmarshaler); ok {
		b, err := bridge.Raw(data)
		if err != nil {
			return err
		}
		return m.UnmarshalJSON(b)
	}
	if m, ok := v.(textUnmarshaler); ok {
		text, err := bridge.Unquote(data)
		if err != nil || text == nil {
			return err
		}
		return m.UnmarshalText(text)
	}
	r := reflect.ValueOf(v)
	if r.Kind() != reflect.Ptr || r.IsNil() {
		return bridge.Unmarshal(data, v, o.strict, o.numbers, nil)
	}
	row := r.Elem()
	t := row.Type()
	dynamic := t == anyType && (row.IsNil() || row.Elem().Kind() != reflect.Ptr)
	if dynamic || collectionType(t) && needsDecoder(t.Elem(), nil) {
		b, err := bridge.Raw(data)
		if err != nil {
			return err
		}
		if dynamic && (b[0] == '{' || b[0] == '[') {
			// Keep interface payloads in script storage so type assertions
			// and subsequent mutations operate on the original container.
			var dst any = new(map[string]any)
			if b[0] == '[' {
				dst = new([]any)
			}
			target := reflect.ValueOf(dst).Elem()
			if err := o.items(b, target); err != nil {
				return err
			}
			row.Set(target)
			return nil
		}
		open := byte('[')
		if t.Kind() == reflect.Map {
			open = '{'
		}
		if b[0] == open || b[0] == 'n' {
			return o.items(b, row)
		}
	}
	if row.Kind() == reflect.Struct {
		return bridge.Unmarshal(data, v, o.strict, o.numbers, func(i int, b []byte) (bool, error) {
			f := row.Field(i)
			if b == nil {
				return f.CanInterface() && needsDecoder(f.Type(), nil), nil
			}
			return true, o.decode(b, f.Addr().Interface())
		})
	}
	return bridge.Unmarshal(data, v, o.strict, o.numbers, nil)
}

type Encoder struct {
	out            io.Writer
	prefix, indent string
	escape         bool
	err            error
}

func NewEncoder(w io.Writer) *Encoder              { return &Encoder{out: w, escape: true} }
func (e *Encoder) SetIndent(prefix, indent string) { e.prefix, e.indent = prefix, indent }
func (e *Encoder) SetEscapeHTML(on bool)           { e.escape = on }
func (e *Encoder) Encode(v any) error {
	if e.err != nil {
		return e.err
	}
	b, err := marshal(v, e)
	if err != nil {
		return err
	}
	_, e.err = e.out.Write(b)
	return e.err
}

type Decoder struct {
	decodeOptions
	reader io.Reader
	state  any
}

func NewDecoder(r io.Reader) *Decoder { return &Decoder{reader: r, state: bridge.NewDecoder()} }
func (d *Decoder) Decode(v any) error {
	data, err := bridge.Next(d.state, d.reader.Read)
	if err != nil {
		return err
	}
	return d.decode(data, v)
}

func (d *Decoder) UseNumber()             { d.numbers = true; bridge.UseNumber(d.state) }
func (d *Decoder) DisallowUnknownFields() { d.strict = true }
func (d *Decoder) InputOffset() int64     { return bridge.InputOffset(d.state) }
func (d *Decoder) More() bool             { return bridge.More(d.state, d.reader.Read) }
func (d *Decoder) Buffered() io.Reader    { return bytes.NewReader(bridge.Buffered(d.state)) }

type Token any
type Delim rune

func (d Delim) String() string { return string(rune(d)) }
func (d *Decoder) Token() (Token, error) {
	v, delim, err := bridge.Token(d.state, d.reader.Read)
	if delim != 0 {
		return Delim(delim), err
	}
	return v, err
}
