package engine

import (
	"io"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestCallFrameSettersClearDirtySlots(t *testing.T) {
	value := new(int)
	cases := []struct {
		name string
		set  func(CallFrame)
		want Slot
	}{
		{name: "any", set: func(f CallFrame) { f.SetAny(0, value) }, want: Slot{X: value}},
		{name: "nil", set: func(f CallFrame) { f.SetAny(0, nil) }},
		{name: "error", set: func(f CallFrame) { f.SetError(0, io.EOF) }, want: Slot{X: io.EOF}},
		{name: "int", set: func(f CallFrame) { f.SetInt(0, 7) }, want: Slot{I: 7}},
		{name: "float", set: func(f CallFrame) { f.SetFloat64(0, 3.5) }, want: Slot{F: 3.5}},
		{name: "bool", set: func(f CallFrame) { f.SetBool(0, true) }, want: Slot{B: true}},
		{name: "string", set: func(f CallFrame) { f.SetString(0, "ixgo") }, want: Slot{Text: "ixgo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dirty := Slot{Kind: vm.IntKind, X: &struct{}{}, Text: "stale", I: 99, F: 4.5, B: true}
			f := CallFrame{regs: []Slot{dirty}, site: HostCallSite{ResCount: 1}}
			tc.set(f)
			if f.regs[0] != tc.want {
				t.Fatalf("result = %#v, want %#v", f.regs[0], tc.want)
			}
			f.regs[0] = Slot{}
			f.callback = &hostReentry{results: []Slot{dirty}}
			tc.set(f)
			if f.callback.results[0] != tc.want || f.regs[0] != (Slot{}) {
				t.Fatalf("callback result = %#v, register = %#v", f.callback.results[0], f.regs[0])
			}
		})
	}
}

func TestCallFrameScalarSettersReuseCleanSlots(t *testing.T) {
	regs := make([]Slot, 3)
	f := CallFrame{regs: regs, site: HostCallSite{ResBase: 1, ResCount: 2}}
	f.SetInt(0, -4)
	f.SetFloat64(1, 2.25)
	if regs[1] != (Slot{I: -4}) || regs[2] != (Slot{F: 2.25}) {
		t.Fatalf("scalar results = %#v, want clean scalar slots", regs)
	}
	f.SetString(0, "clean")
	if regs[1] != (Slot{Text: "clean"}) {
		t.Fatalf("clean string result = %#v, want clean string slot", regs[1])
	}
}
