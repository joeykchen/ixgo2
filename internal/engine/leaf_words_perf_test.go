package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func BenchmarkLeafRunWordsAdd(b *testing.B) {
	p := &leafPlan{Leaf: plan.Leaf{Ops: []vm.Instruction{{Op: vm.IAdd, D: 2, A: 0, B: 1}}, Result: 2}}
	r := []vm.Word{vm.IntWord(1), vm.IntWord(2), 0}
	b.ReportAllocs()
	for b.Loop() {
		r[0], r[1] = vm.IntWord(1), vm.IntWord(2)
		if got := p.runWords(r); got != vm.IntWord(3) {
			b.Fatal(got)
		}
	}
}

func BenchmarkLeafRunWordsFourOps(b *testing.B) {
	p := &leafPlan{Leaf: plan.Leaf{Ops: []vm.Instruction{
		{Op: vm.IAdd, D: 2, A: 0, B: 1},
		{Op: vm.IMul, D: 3, A: 2, B: 1},
		{Op: vm.ISub, D: 4, A: 3, B: 0},
		{Op: vm.IAddImm, D: 5, A: 4, B: 7},
	}, Result: 5}}
	r := []vm.Word{vm.IntWord(1), vm.IntWord(2), 0, 0, 0, 0}
	b.ReportAllocs()
	for b.Loop() {
		r[0], r[1] = vm.IntWord(1), vm.IntWord(2)
		if got := p.runWords(r); got != vm.IntWord(12) {
			b.Fatal(got)
		}
	}
}
