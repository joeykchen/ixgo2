package engine

import (
	"reflect"
	"testing"
)

func TestCallFrameScalarSettersClearDirtySlots(t *testing.T) {
	cases := []struct {
		name string
		set  func(CallFrame)
		want Slot
	}{
		{name: "int", set: func(f CallFrame) { f.SetInt(0, 7) }, want: Slot{I: 7}},
		{name: "float", set: func(f CallFrame) { f.SetFloat64(0, 3.5) }, want: Slot{F: 3.5}},
		{name: "bool", set: func(f CallFrame) { f.SetBool(0, true) }, want: Slot{B: true}},
		{name: "string", set: func(f CallFrame) { f.SetString(0, "ixgo") }, want: Slot{Text: "ixgo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			regs := []Slot{{X: &struct{}{}, Text: "stale", I: 99, F: 4.5, B: true}}
			f := CallFrame{regs: regs, site: HostCallSite{ResCount: 1}}
			tc.set(f)
			if !reflect.DeepEqual(regs[0], tc.want) {
				t.Fatalf("result = %#v, want %#v", regs[0], tc.want)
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

func TestCallFrameScalarSettersUseCallbackResultWindow(t *testing.T) {
	results := []Slot{{X: &struct{}{}, Text: "stale"}}
	f := CallFrame{regs: make([]Slot, 1), site: HostCallSite{ResCount: 1}, callback: &hostReentry{results: results}}
	f.SetString(0, "callback")
	if results[0] != (Slot{Text: "callback"}) {
		t.Fatalf("callback result = %#v, want callback string", results[0])
	}
}
