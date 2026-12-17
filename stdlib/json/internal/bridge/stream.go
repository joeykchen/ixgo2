//go:build go1.27

package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
)

// Reader callbacks belong to the VM. Request the next chunk only when
// the native decoder has exhausted its buffered input.
var needInput = errors.New("awaiting reader input")

type decoder struct {
	*jsontext.Decoder
	data []byte
	eof  bool
}

func (d *decoder) Read(p []byte) (int, error) {
	if len(d.data) == 0 {
		if d.eof {
			return 0, io.EOF
		}
		return 0, needInput
	}
	n := copy(p, d.data)
	d.data = d.data[n:]
	return n, nil
}

func NewDecoder(args any) any {
	d := new(decoder)
	d.Decoder = jsontext.NewDecoder(d, native(args.([]any)[1:])...)
	return d
}

func Read(state, chunk any) (any, error) {
	d := state.(*decoder)
	if chunk != nil {
		d.data = chunk.([]byte)
		d.eof = len(d.data) == 0
	}
	b, err := d.ReadValue()
	if errors.Is(err, needInput) {
		return nil, nil
	}
	return []byte(b), err
}

type encoder struct {
	buf bytes.Buffer
	*jsontext.Encoder
}

func NewEncoder(args any) any {
	e := new(encoder)
	e.Encoder = jsontext.NewEncoder(&e.buf, native(args.([]any)[1:])...)
	return e
}

func Token(v any) any {
	switch x := v.(type) {
	case string:
		return jsontext.String(x)
	case bool:
		return jsontext.Bool(x)
	case int64:
		return jsontext.Int(x)
	case uint64:
		return jsontext.Uint(x)
	case float64:
		return jsontext.Float(x)
	case float32:
		return jsontext.Float32(x)
	}
	return jsontext.Token{}
}

func Write(state, value any) (any, error) {
	e := state.(*encoder)
	var err error
	if data, ok := value.([]byte); ok {
		err = e.WriteValue(data)
	} else {
		tok, _ := value.(jsontext.Token)
		err = e.WriteToken(tok)
	}
	b := e.buf.Bytes()
	e.buf.Reset()
	return b, err
}

func Index(state, level any) (any, error) {
	stream := state.(interface {
		StackIndex(int) (jsontext.Kind, int64)
	})
	k, n := stream.StackIndex(level.(int))
	return []any{byte(k), n}, nil
}
