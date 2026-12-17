//go:build go1.27

package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
)

type small struct {
	src   string
	reads int
}

func (r *small) Read(dst []byte) (int, error) {
	r.reads++
	if len(r.src) == 0 {
		return 0, io.EOF
	}
	dst[0] = r.src[0]
	r.src = r.src[1:]
	return 1, nil
}

type Item struct{ Key string }

func main() {
	s := "hello"
	m := json.MarshalFunc[*string](func(s *string) ([]byte, error) { return jsontext.AppendQuote(nil, *s+"!") })
	for _, x := range []any{s, &s} {
		b, e := json.Marshal(x, json.WithMarshalers(m))
		if e != nil || string(b) != "\"hello!\"" {
			panic("typed marshal")
		}
	}
	if b, e := json.Marshal((*string)(nil), json.WithMarshalers(m)); e != nil || string(b) != "null" {
		panic("nil")
	}
	if b, e := json.Marshal(42, json.WithMarshalers(m)); e != nil || string(b) != "42" {
		panic("fallback")
	}
	obj := Item{"ok"}
	if b, e := json.Marshal(obj); e != nil || string(b) != `{"Key":"ok"}` {
		panic("record fallback")
	}
	if err := json.Unmarshal([]byte(`{"Key":"changed"}`), &obj); err != nil || obj.Key != "changed" {
		panic("record update")
	}
	if b, e := json.Marshal(&obj); e != nil || string(b) != `{"Key":"changed"}` {
		panic("pointer fallback")
	}
	var dst map[string]int
	if err := json.Unmarshal([]byte(`{"v":42}`), &dst); err != nil || dst["v"] != 42 {
		panic("map update")
	}
	obj.Key = "ok"
	mt := json.MarshalToFunc[*Item](func(e *jsontext.Encoder, v *Item) error { return e.WriteToken(jsontext.String(v.Key)) })
	if b, e := json.Marshal(&obj, json.WithMarshalers(mt)); e != nil || string(b) != "\"ok\"" {
		panic("record")
	}
	invalid := json.MarshalFunc[string](func(v string) ([]byte, error) { return []byte("!"), nil })
	if _, e := json.Marshal(s, json.WithMarshalers(invalid)); e == nil {
		panic("invalid callback")
	}
	failed := json.MarshalFunc[string](func(v string) ([]byte, error) { return nil, errors.New("failed") })
	if _, e := json.Marshal(s, json.WithMarshalers(failed)); e == nil {
		panic("missing callback error")
	}
	var n int
	u := json.UnmarshalFunc[*int](func(raw []byte, n *int) error { *n = len(raw); return nil })
	if e := json.Unmarshal([]byte(" 1234 "), &n, json.WithUnmarshalers(u)); e != nil || n != 4 {
		panic("unmarshal bytes")
	}
	if e := json.Unmarshal([]byte("21"), &n); e != nil || n != 21 {
		panic("number")
	}
	if e := json.Unmarshal([]byte("garbage"), &n); e == nil {
		panic("invalid syntax")
	}
	if e := json.Unmarshal([]byte("21 22"), &n); e == nil {
		panic("multiple")
	}
	if e := json.Unmarshal([]byte("true"), nil); e == nil {
		panic("nil destination")
	}
	r := &small{src: "[1,2] 134 \"y中\""}
	dec := jsontext.NewDecoder(r)
	if r.reads != 0 {
		panic("eager read")
	}
	uf := json.UnmarshalFromFunc[*string](func(d *jsontext.Decoder, p *string) error {
		b, e := d.ReadValue()
		*p = string(b)
		return e
	})
	if e := json.UnmarshalDecode(dec, &s, json.WithUnmarshalers(uf)); e != nil || s != "[1,2]" || r.reads > 6 {
		panic("stream")
	}
	if e := json.UnmarshalDecode(dec, &n); e != nil || n != 134 {
		panic("stream number")
	}
	if e := json.UnmarshalDecode(dec, &s); e != nil || s != "y中" {
		panic("stream string")
	}
	if _, e := dec.ReadValue(); e != io.EOF {
		panic("EOF")
	}
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf)
	if enc.WriteToken(jsontext.Int(4)) != nil || enc.WriteValue([]byte(" { \"x\" : 1 } ")) != nil || buf.String() != "4\n{\"x\":1}\n" {
		panic("output")
	}

	noRead := json.UnmarshalFromFunc[*string](func(d *jsontext.Decoder, p *string) error { return nil })
	if json.UnmarshalDecode(jsontext.NewDecoder(bytes.NewReader([]byte("1"))), &s, json.WithUnmarshalers(noRead)) == nil {
		panic("empty callback")
	}
	twice := json.MarshalToFunc[string](func(e *jsontext.Encoder, s string) error {
		if err := e.WriteToken(jsontext.String(s)); err != nil {
			return err
		}
		return e.WriteToken(jsontext.String(s))
	})
	if json.MarshalEncode(enc, s, json.WithMarshalers(twice)) == nil {
		panic("extra callback output")
	}
}
