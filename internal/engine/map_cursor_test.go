package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestScriptMapCursorOutputs(t *testing.T) {
	for _, tc := range []struct {
		k   Kind
		key Slot
	}{
		{Integer, vm.Integer(-2)}, {Floating, vm.Number(1.25)}, {Boolean, vm.Boolean(true)}, {Text, vm.Str("x")},
		{Int8Kind, vm.Integer(3)}, {Uint16Kind, vm.Integer(4)}, {Float32Kind, vm.Number(0.25)},
		{AnyKind, Slot{X: 42}}, {AnyKind, Slot{}},
	} {
		m := makeMapStorage(Reg(tc.k), 0)
		v := Slot{X: new(int)}
		mapPut(m, tc.key, v)
		for _, arity := range []int{1, 2} {
			it := mapIterator(m)
			stale := Slot{X: v.X, Text: "stale", I: 77}
			r := []Slot{{}, stale, stale}
			mapNext(it, r[:arity+1])
			if !r[0].B || r[1] != tc.key || arity == 2 && r[2] != v || arity == 1 && r[2] != stale {
				t.Errorf("%v arity %d: %+v", tc.k, arity, r)
			}
		}
	}
}
