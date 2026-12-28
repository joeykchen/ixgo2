package libcall

import (
	"math/bits"
	"math/rand/v2"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Lemire's multiply-high reduction. Reject the short interval of low
// products so every accepted value in [0, n) has the same probability.
func reduceDraw(x, n uint64) (uint64, bool) {
	if n&(n-1) == 0 {
		return x & (n - 1), true
	}
	hi, lo := bits.Mul64(x, n)
	return hi, lo >= n || lo >= -n%n
}

// Keep state by value so copied PCGs evolve independently. The zero
// generator must compare equal to a default-initialized script value.
func pcgState(p rand.PCG) Slot {
	if p == (rand.PCG{}) {
		return Slot{}
	}
	return Slot{X: p}
}

var Rand = map[string]Adapter{
	"random": Func[func() uint64](func(r []Slot, d, _, _ uint16) { r[d] = Slot{I: int(rand.Uint64())} }),
	"reduce": Func[func(uint64, uint64) (uint64, bool)](func(r []Slot, d, x, y uint16) {
		v, ok := reduceDraw(uint64(r[x].I), uint64(r[y].I))
		r[d], r[d+1] = Slot{I: int(v)}, vm.Boolean(ok)
	}),
	"pcg": Func[func(uint64, uint64) any](func(r []Slot, d, x, y uint16) {
		r[d] = pcgState(*rand.NewPCG(uint64(r[x].I), uint64(r[y].I)))
	}),
	"step": Func[func(any) (any, uint64)](func(r []Slot, d, x, _ uint16) {
		p, _ := r[x].X.(rand.PCG)
		n := p.Uint64()
		r[d], r[d+1] = pcgState(p), Slot{I: int(n)}
	}),
}
