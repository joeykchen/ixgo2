package libcall

import (
	"hash/maphash"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Snapshot on writes so assigning a Hash preserves two independent streams.
func hashWrite[T any](write func(*maphash.Hash, Slot)) Adapter {
	return Func[func(any, T) any](func(r []Slot, d, x, y uint16) {
		h := r[x].X.(maphash.Hash)
		write(&h, r[y])
		r[d] = Slot{X: h}
	})
}

func hashSeed(v Slot) maphash.Seed {
	s, _ := v.X.(maphash.Seed)
	return s
}

// Hash uses the same comparable keys as script map lookups.
func Hash(key func(Slot) any) map[string]Adapter {
	return map[string]Adapter{
		"makeSeed": Func[func() any](func(r []Slot, d, _, _ uint16) { r[d] = Slot{X: maphash.MakeSeed()} }),
		"start": Func[func(any) any](func(r []Slot, d, x, _ uint16) {
			var h maphash.Hash
			h.SetSeed(hashSeed(r[x]))
			r[d] = Slot{X: h}
		}),
		"seed": Func[func(any) any](func(r []Slot, d, x, _ uint16) {
			h := r[x].X.(maphash.Hash)
			r[d] = Slot{X: h.Seed()}
		}),
		"bytes": Func[func(any, []byte) uint64](func(r []Slot, d, x, y uint16) {
			r[d] = Slot{I: int(maphash.Bytes(hashSeed(r[x]), vm.SliceArg[byte](&r[y])))}
		}),
		"stringHash": Func[func(any, string) uint64](func(r []Slot, d, x, y uint16) {
			r[d] = Slot{I: int(maphash.String(hashSeed(r[x]), r[y].Text()))}
		}),
		"writeByte":   hashWrite[byte](func(h *maphash.Hash, s Slot) { h.WriteByte(byte(s.I)) }),
		"write":       hashWrite[[]byte](func(h *maphash.Hash, s Slot) { h.Write(vm.SliceArg[byte](&s)) }),
		"writeString": hashWrite[string](func(h *maphash.Hash, s Slot) { h.WriteString(s.Text()) }),
		"sum64": Func[func(any) uint64](func(r []Slot, d, x, _ uint16) {
			h := r[x].X.(maphash.Hash)
			r[d] = Slot{I: int(h.Sum64())}
		}),
		"sum": Func[func(any, []byte) []byte](func(r []Slot, d, x, y uint16) {
			h := r[x].X.(maphash.Hash)
			r[d] = Slot{X: h.Sum(vm.SliceArg[byte](&r[y]))}
		}),
		"hashValue": Func[func(any, any) uint64](func(r []Slot, d, x, y uint16) {
			r[d] = Slot{I: int(maphash.Comparable(hashSeed(r[x]), key(r[y])))}
		}),
		"writeComparable": hashWrite[any](func(h *maphash.Hash, s Slot) { maphash.WriteComparable(h, key(s)) }),
	}
}
