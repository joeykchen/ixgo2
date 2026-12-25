package bytecode

import "testing"

func TestDebugTypes(t *testing.T) {
	type ref = DebugRef[uint32]
	sig := &DebugSignature{Params: []DebugField{{Name: "x", Basic: DebugByte}}, Results: []DebugField{{Basic: DebugRune}}}
	for _, r := range []ref{{Basic: 2}, {Signature: sig}, {Function: true, Signature: sig}, {Signature: &DebugSignature{}}} {
		if !r.ValidType() {
			t.Errorf("rejected %+v", r)
		}
	}
	for _, r := range []ref{
		{}, {Basic: DebugUnsafePointer}, {Basic: DebugRune + 1}, {Function: true, Basic: 2}, {Basic: 2, Signature: sig},
		{Signature: &DebugSignature{Params: []DebugField{{}}}},
		{Signature: &DebugSignature{Results: []DebugField{{Basic: DebugUnsafePointer}}}},
	} {
		if r.ValidType() {
			t.Errorf("accepted %+v", r)
		}
	}
	s := &DebugSignature{Params: make([]DebugField, MaxDebugParams)}
	for i := range s.Params {
		s.Params[i].Basic = 2
	}
	r := ref{Signature: s}
	if !r.ValidType() {
		t.Error("rejected signature at limit")
	}
	s.Results = []DebugField{{Basic: 2}}
	if r.ValidType() {
		t.Error("accepted oversized signature")
	}
}
