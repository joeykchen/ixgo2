// Package jsonv1 provides opt-in encoding/json bindings for data values.
package jsonv1

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"reflect"

	x "github.com/joeykchen/ixgo2/runtime"
)

//go:embed _json.go
var source string

// Bindings returns a fresh table. Use the same bindings to load cached code.
func Bindings() x.Bindings {
	const host = "github.com/joeykchen/ixgo2/stdlib/jsonv1/bridge."
	return x.Bindings{
		"encoding/json": x.SourcePackage{"json.go": source},
		// Bind by package and declared name. The script retains its methods
		// while the native codec recognizes Number, including nested fields.
		host + "Number": reflect.TypeFor[json.Number](),
		host + "Int64": x.HostFunc[func(string) (int64, error)](func(f x.CallFrame) {
			n, err := json.Number(f.String(0)).Int64()
			f.SetInt(0, int(n))
			f.SetError(1, err)
		}),
		host + "Float64": x.HostFunc[func(string) (float64, error)](func(f x.CallFrame) {
			n, err := json.Number(f.String(0)).Float64()
			f.SetFloat64(0, n)
			f.SetError(1, err)
		}),
		host + "UseNumber": x.HostFunc[func(any)](func(f x.CallFrame) { f.Any(0).(*decoder).UseNumber() }),
		host + "Valid":     x.HostFunc[func([]byte) bool](func(f x.CallFrame) { f.SetBool(0, json.Valid(x.HostSlice[byte](f, 0))) }),
		host + "Compact": bytesResult[func([]byte) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			var dst bytes.Buffer
			err := json.Compact(&dst, x.HostSlice[byte](f, 0))
			return dst.Bytes(), err
		}),
		host + "Indent": bytesResult[func([]byte, string, string) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			var dst bytes.Buffer
			err := json.Indent(&dst, x.HostSlice[byte](f, 0), f.String(1), f.String(2))
			return dst.Bytes(), err
		}),
		host + "HTMLEscape": x.HostFunc[func([]byte) []byte](func(f x.CallFrame) {
			var dst bytes.Buffer
			json.HTMLEscape(&dst, x.HostSlice[byte](f, 0))
			x.SetHostSlice(f, 0, dst.Bytes())
		}),
		host + "Raw": bytesResult[func([]byte) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			var v json.RawMessage
			err := json.Unmarshal(x.HostSlice[byte](f, 0), &v)
			return v, err
		}),
		host + "Unquote": bytesResult[func([]byte) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			var s *string
			if err := json.Unmarshal(x.HostSlice[byte](f, 0), &s); err != nil || s == nil {
				return nil, err
			}
			return []byte(*s), nil
		}),
		host + "Marshal": bytesResult[func(any, func(any) (any, error)) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			v, err := encodable(f)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}),
		host + "Encode": bytesResult[func(any, func(any) (any, error), string, string, bool) ([]byte, error)](func(f x.CallFrame) ([]byte, error) {
			v, err := encodable(f)
			if err != nil {
				return nil, err
			}
			var dst bytes.Buffer
			e := json.NewEncoder(&dst)
			e.SetIndent(f.String(2), f.String(3))
			e.SetEscapeHTML(f.Bool(4))
			err = e.Encode(v)
			return dst.Bytes(), err
		}),
		host + "Unmarshal": x.HostFunc[func([]byte, any, bool, bool, func(int, []byte) (bool, error)) error](unmarshal),
		host + "NewDecoder": x.HostFunc[func() any](func(f x.CallFrame) {
			d := new(decoder)
			d.Decoder = json.NewDecoder(d)
			f.SetAny(0, d)
		}),
		host + "Token": x.HostFunc[func(any, func([]byte) (int, error)) (any, rune, error)](read(func(f x.CallFrame, d *json.Decoder) {
			v, err := d.Token()
			delim, ok := v.(json.Delim)
			if ok {
				v = nil
			}
			f.SetAny(0, v)
			f.SetInt(1, int(delim))
			f.SetError(2, err)
		})),
		host + "Next": x.HostFunc[func(any, func([]byte) (int, error)) ([]byte, error)](read(func(f x.CallFrame, d *json.Decoder) {
			var data json.RawMessage
			err := d.Decode(&data)
			x.SetHostSlice(f, 0, []byte(data))
			f.SetError(1, err)
		})),
		host + "More":        x.HostFunc[func(any, func([]byte) (int, error)) bool](read(func(f x.CallFrame, d *json.Decoder) { f.SetBool(0, d.More()) })),
		host + "InputOffset": x.HostFunc[func(any) int64](func(f x.CallFrame) { f.SetInt(0, int(f.Any(0).(*decoder).InputOffset())) }),
		host + "Buffered": x.HostFunc[func(any) []byte](func(f x.CallFrame) {
			b, _ := io.ReadAll(f.Any(0).(*decoder).Buffered())
			x.SetHostSlice(f, 0, b)
		}),
	}
}

func bytesResult[Sig any](use func(x.CallFrame) ([]byte, error)) x.HostSpec {
	return x.HostFunc[Sig](func(f x.CallFrame) {
		b, err := use(f)
		x.SetHostSlice(f, 0, b)
		f.SetError(1, err)
	})
}

// Let encoding/json validate, compact and escape method output. Unlike
// RawMessage, a nil result from a custom method is invalid JSON.
type encoded []byte

func (b encoded) MarshalJSON() ([]byte, error) { return b, nil }

func encodable(f x.CallFrame) (any, error) {
	encode := f.Callback(1)
	return x.NativeValue(f.Any(0), func(v any) (any, bool, error) {
		r := encode(x.Any(v))
		if e := callbackError(r[1]); e != nil {
			return nil, true, e
		}
		value := r[0].Interface()
		if b, ok := value.([]byte); ok {
			value = encoded(b)
		}
		return value, value != nil, nil
	})
}

func callbackError(v x.Value) error {
	e := v.Interface()
	if e == nil {
		return nil
	}
	if err, ok := e.(error); ok {
		return err
	}
	return errors.New("json: script callback returned an error")
}

// Keep the decoder's read-ahead buffer across calls. The callback is
// borrowed only while the interpreter has parked the current call.
type decoder struct {
	*json.Decoder
	read x.HostCallback
}

func (d *decoder) Read(p []byte) (int, error) {
	v := d.read(x.Bytes(p))
	return v[0].Int(), callbackError(v[1])
}

func read(use func(x.CallFrame, *json.Decoder)) x.HostInvoker {
	return func(f x.CallFrame) {
		d := f.Any(0).(*decoder)
		d.read = f.Callback(1)
		defer func() { d.read = nil }()
		use(f, d.Decoder)
	}
}

// Delegate field selection, tags, case folding and validation to encoding/json.
// Save raw bytes only for fields with a script decoder. Invoke their methods
// after ordinary fields have been written back into the original record.
func unmarshal(f x.CallFrame) {
	data, field := x.HostSlice[byte](f, 0), f.Callback(4)
	decode := func(dst any) error {
		if !f.Bool(2) && !f.Bool(3) {
			return json.Unmarshal(data, dst)
		}
		d := json.NewDecoder(bytes.NewReader(data))
		if f.Bool(2) {
			d.DisallowUnknownFields()
		}
		if f.Bool(3) {
			d.UseNumber()
		}
		return d.Decode(dst)
	}
	var pending []int
	var shadow reflect.Value
	err := f.WithNative(1, func(dst any) error {
		if field == nil {
			return decode(dst)
		}
		row := reflect.ValueOf(dst).Elem()
		if !row.IsValid() || row.Kind() != reflect.Struct {
			return decode(dst)
		}
		fields := make([]reflect.StructField, row.NumField())
		for i := range fields {
			fields[i] = row.Type().Field(i)
			if field(x.Int(i), x.Bytes(nil))[0].Bool() {
				fields[i].Type = reflect.TypeFor[json.RawMessage]()
				pending = append(pending, i)
			}
		}
		if len(pending) == 0 {
			return decode(dst)
		}
		shadow = reflect.New(reflect.StructOf(fields)).Elem()
		for i := range fields {
			if fields[i].Type == row.Field(i).Type() {
				shadow.Field(i).Set(row.Field(i))
			}
		}
		err := decode(shadow.Addr().Interface())
		for i := range fields {
			if fields[i].Type == row.Field(i).Type() {
				row.Field(i).Set(shadow.Field(i))
			}
		}
		return err
	})
	if err == nil {
		for _, i := range pending {
			if raw := shadow.Field(i).Bytes(); raw != nil {
				if err = callbackError(field(x.Int(i), x.Bytes(raw))[1]); err != nil {
					break
				}
			}
		}
	}
	f.SetError(0, err)
}
