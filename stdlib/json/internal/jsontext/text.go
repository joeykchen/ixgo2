//go:build go1.27

// Package jsontext provides the generic text operations for scripts.
package jsontext

import (
	"github.com/joeykchen/ixgo2/stdlib/json/internal/bridge"
	"github.com/joeykchen/ixgo2/stdlib/json/internal/options"
)

type Options = *options.Option
type Value []byte

func result(b any, err error) ([]byte, error) { return b.([]byte), err }

func AppendQuote[B ~string | ~[]byte](dst []byte, src B) ([]byte, error) {
	return result(bridge.Quote(dst, string(src)))
}

func AppendUnquote[B ~string | ~[]byte](dst []byte, src B) ([]byte, error) {
	return result(bridge.Unquote(dst, string(src)))
}

func AppendFormat[B ~string | ~[]byte](dst []byte, src B, opts ...Options) ([]byte, error) {
	return result(bridge.Format(dst, options.Args(string(src), opts)))
}

func option(name string, v any) Options {
	value, err := bridge.Option(name, v)
	if err != nil {
		panic(err)
	}
	return &options.Option{Native: value}
}

func AllowDuplicateNames(v bool) Options   { return option("AllowDuplicateNames", v) }
func AllowInvalidUTF8(v bool) Options      { return option("AllowInvalidUTF8", v) }
func CanonicalizeRawFloats(v bool) Options { return option("CanonicalizeRawFloats", v) }
func CanonicalizeRawInts(v bool) Options   { return option("CanonicalizeRawInts", v) }
func EscapeForHTML(v bool) Options         { return option("EscapeForHTML", v) }
func EscapeForJS(v bool) Options           { return option("EscapeForJS", v) }
func Multiline(v bool) Options             { return option("Multiline", v) }
func PreserveRawStrings(v bool) Options    { return option("PreserveRawStrings", v) }
func ReorderRawObjects(v bool) Options     { return option("ReorderRawObjects", v) }
func SpaceAfterColon(v bool) Options       { return option("SpaceAfterColon", v) }
func SpaceAfterComma(v bool) Options       { return option("SpaceAfterComma", v) }
func WithIndent(v string) Options          { return option("WithIndent", v) }
func WithIndentPrefix(v string) Options    { return option("WithIndentPrefix", v) }
