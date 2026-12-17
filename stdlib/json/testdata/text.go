//go:build go1.27

package main

import "encoding/json/jsontext"

type data []byte
type name string

func main() {
	dst := make([]byte, 1, 128)
	dst[0] = '>'
	q, e := jsontext.AppendQuote(dst, data("x\n<\""))
	if e != nil || string(q) != ">\"x\\n<\\\"\"" || &q[0] != &dst[0] {
		panic("quote")
	}
	u, e := jsontext.AppendUnquote(nil, name(q[1:]))
	if e != nil || string(u) != "x\n<\"" {
		panic("unquote")
	}
	if _, e = jsontext.AppendUnquote(nil, "\"x\"x"); e == nil {
		panic("bad string")
	}
	if out, e := jsontext.AppendQuote(nil, []byte{255}); e == nil || string(out) != "\"�\"" {
		panic("invalid UTF-8")
	}
	bad := "{\"x\":"
	if out, e := jsontext.AppendFormat(dst, bad); e == nil || string(out) != ">"+bad {
		panic("format error")
	}
	if out, e := jsontext.AppendFormat(dst, jsontext.Value("{\"x\": 1}")); e != nil || string(out) != ">{\"x\":1}" {
		panic("format")
	}
	if out, e := jsontext.AppendFormat(dst, "{\"x\":1,\"x\":2}", jsontext.AllowDuplicateNames(true), jsontext.SpaceAfterColon(true)); e != nil || string(out) != ">{\"x\": 1,\"x\": 2}" {
		panic("duplicate")
	}
	if out, e := jsontext.AppendFormat(nil, "[1,2]", jsontext.WithIndent(" ")); e != nil || string(out) != "[\n 1,\n 2\n]" {
		panic("indent")
	}
}
