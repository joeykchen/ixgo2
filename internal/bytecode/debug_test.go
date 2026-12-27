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

// The reader must never accept a forward reference. Repeated references
// cost only the ordinal, regardless of the length of the declaration.
func TestSharedDebugSignatures(t *testing.T) {
	a := &DebugSignature{Params: []DebugField{{Name: "longParameterName", Basic: 2}}}
	b := &DebugSignature{}
	w := newWriter()
	w.signature(&a)
	w.signature(&b)
	start := len(w.data)
	w.signature(&a)
	w.signature(&b)
	if got := w.data[start:]; len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Fatalf("back references: %x", got)
	}
	r := newReader(w.data)
	var first, second, again *DebugSignature
	r.signature(&first)
	r.signature(&second)
	r.signature(&again)
	if first == second || first != again || first.Params[0] != a.Params[0] {
		t.Fatal("lost sharing or merged distinct declarations")
	}
	r.signature(&again)
	if second != again || len(r.remaining()) != 0 || r.depth != 0 || w.depth != 0 || r.nodesLeft != w.nodesLeft {
		t.Fatal("inconsistent traversal")
	}
	if err := attempt(func() { newReader([]byte{1}).signature(&again) }); err != errData {
		t.Fatalf("forward reference: %v", err)
	}
}

func TestDebugOperandWindows(t *testing.T) {
	refs := []DebugRef[uint32]{{Name: "a", Basic: 2}, {Name: "b", Basic: 2, PC: 2, Src: 1}}
	if !ValidDebugRefs(refs, 3, 2) || ValidDebugRefs(refs, 2, 2) || ValidDebugRefs(refs, 3, 1) {
		t.Fatal("incorrect debug frame bounds")
	}
	refs[0].PC = refs[1].PC
	if ValidDebugRefs(refs, 3, 2) {
		t.Fatal("accepted duplicate debug operand")
	}
}
