package engine

import "testing"

func BenchmarkCallFrameScalarSetters(b *testing.B) {
	regs := make([]Slot, 3)
	f := CallFrame{regs: regs, site: HostCallSite{ResBase: 1, ResCount: 2}}
	b.ReportAllocs()
	for b.Loop() {
		f.SetInt(0, 7)
		f.SetFloat64(1, 3.5)
	}
}
