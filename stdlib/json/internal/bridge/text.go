//go:build go1.27

// Package bridge binds concrete JSON operations over the VM's boxed boundary.
package bridge

import (
	"encoding/json/jsontext"
	"fmt"
)

func Quote(dst, src any) (any, error) {
	return jsontext.AppendQuote(dst.([]byte), src.(string))
}

func Unquote(dst, src any) (any, error) {
	return jsontext.AppendUnquote(dst.([]byte), src.(string))
}

func native(args []any) []jsontext.Options {
	opts := make([]jsontext.Options, len(args))
	for i, o := range args {
		opts[i] = o.(jsontext.Options)
	}
	return opts
}

func Format(dst, raw any) (any, error) {
	args := raw.([]any)
	return jsontext.AppendFormat(dst.([]byte), args[0].(string), native(args[1:])...)
}

var flags = map[string]func(bool) jsontext.Options{
	"AllowDuplicateNames":   jsontext.AllowDuplicateNames,
	"AllowInvalidUTF8":      jsontext.AllowInvalidUTF8,
	"CanonicalizeRawFloats": jsontext.CanonicalizeRawFloats,
	"CanonicalizeRawInts":   jsontext.CanonicalizeRawInts,
	"EscapeForHTML":         jsontext.EscapeForHTML,
	"EscapeForJS":           jsontext.EscapeForJS,
	"Multiline":             jsontext.Multiline,
	"PreserveRawStrings":    jsontext.PreserveRawStrings,
	"ReorderRawObjects":     jsontext.ReorderRawObjects,
	"SpaceAfterColon":       jsontext.SpaceAfterColon,
	"SpaceAfterComma":       jsontext.SpaceAfterComma,
}

func Option(name, v any) (any, error) {
	switch name {
	case "WithIndent":
		return jsontext.WithIndent(v.(string)), nil
	case "WithIndentPrefix":
		return jsontext.WithIndentPrefix(v.(string)), nil
	}
	if set := flags[name.(string)]; set != nil {
		return set(v.(bool)), nil
	}
	return nil, fmt.Errorf("unknown JSON option %v", name)
}
