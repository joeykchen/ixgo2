package main

import (
	"go/token"
	"go/types"
	"strings"
	"testing"
)

func TestNestedPresence(t *testing.T) {
	schema, err := types.Eval(token.NewFileSet(), nil, token.NoPos,
		"struct { State struct { Live bool; hidden bool; Skip int `ixb:\"-\"` }; Flags []*bool }")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		mode codec
		mask string
	}{
		{codec{"Encode", "Writer", "Write"}, "bytecode.Presence(v.State.Live,v.Flags!=nil)"},
		{codec{"Decode", "Reader", "Read"}, "c.Record(0x3)"},
	} {
		g := generator{codec: tt.mode}
		g.fields(schema.Type.(*types.Struct), false)
		body := g.String()
		if !strings.Contains(body, tt.mask) || strings.Contains(body, "hidden") || strings.Contains(body, "Skip") {
			t.Errorf("%s has incorrect stored fields:\n%s", tt.mode.method, body)
		}
		// The nested boolean uses its record mask. Only slice elements need markers.
		for _, kind := range []string{"Pointer", "Bool"} {
			if strings.Count(body, tt.mode.action+kind+"(") != 1 {
				t.Errorf("%s expected one %s marker:\n%s", tt.mode.method, kind, body)
			}
		}
	}
}
