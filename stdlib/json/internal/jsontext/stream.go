//go:build go1.27

package jsontext

import (
	"io"

	"github.com/joeykchen/ixgo2/stdlib/json/internal/bridge"
	"github.com/joeykchen/ixgo2/stdlib/json/internal/options"
)

type Token struct{ raw any }

func String(s string) Token   { return Token{bridge.Token(s)} }
func Bool(b bool) Token       { return Token{bridge.Token(b)} }
func Int(n int64) Token       { return Token{bridge.Token(n)} }
func Uint(n uint64) Token     { return Token{bridge.Token(n)} }
func Float(n float64) Token   { return Token{bridge.Token(n)} }
func Float32(n float32) Token { return Token{bridge.Token(n)} }

type Encoder struct {
	state any
	out   io.Writer
}

func NewEncoder(w io.Writer, opts ...Options) *Encoder {
	return &Encoder{bridge.NewEncoder(options.Args(nil, opts)), w}
}

func (e *Encoder) WriteToken(tok Token) error { return e.write(tok.raw) }
func (e *Encoder) WriteValue(v Value) error   { return e.write([]byte(v)) }

func (e *Encoder) write(raw any) error {
	b, err := bridge.Write(e.state, raw)
	if err != nil {
		return err
	}
	data := b.([]byte)
	if len(data) == 0 {
		return nil
	}
	n, err := e.out.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

type Decoder struct {
	state   any
	in      io.Reader
	buf     []byte
	pending error
}

func NewDecoder(r io.Reader, opts ...Options) *Decoder {
	return &Decoder{state: bridge.NewDecoder(options.Args(nil, opts)), in: r}
}

func (d *Decoder) ReadValue() (Value, error) {
	var chunk any
	for {
		v, err := bridge.Read(d.state, chunk)
		if err != nil {
			return nil, err
		}
		if v != nil {
			return Value(v.([]byte)), nil
		}
		if d.pending == io.EOF {
			chunk = []byte{}
			continue
		}
		if d.pending != nil {
			err := d.pending
			d.pending = nil
			return nil, err
		}
		if d.buf == nil {
			d.buf = make([]byte, 512)
		}
		n, err := d.in.Read(d.buf)
		d.pending = err
		chunk = nil
		if n != 0 {
			chunk = d.buf[:n]
		}
	}
}

type Kind byte

func stackIndex(state any, depth int) (Kind, int64) {
	v, _ := bridge.Index(state, depth)
	pair := v.([]any)
	return Kind(pair[0].(byte)), pair[1].(int64)
}

func (e *Encoder) StackIndex(i int) (Kind, int64) { return stackIndex(e.state, i) }
func (d *Decoder) StackIndex(i int) (Kind, int64) { return stackIndex(d.state, i) }
