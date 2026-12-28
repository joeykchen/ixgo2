package memo

import (
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestComposition(t *testing.T) {
	for _, tc := range []struct {
		mode Mode
		ops  []vm.ExecOpcode
		want func(int, int) int
	}{
		{Affine, []vm.ExecOpcode{vm.ISub, vm.IMul, vm.INeg, vm.IAdd}, func(x, k int) int { return -(x-k)*k + k }},
		{Bitwise, []vm.ExecOpcode{vm.Xor, vm.Inv, vm.Or}, func(x, k int) int { return ^(x ^ k) | k }},
	} {
		for _, k := range []int{0, 1, -7, math.MaxInt, math.MinInt} {
			composed := tc.mode.Identity()
			for _, op := range tc.ops {
				step, mode := transformFor(op, 0, []vm.Value{{I: k}})
				if mode != tc.mode {
					t.Fatalf("%d mode %d", op, mode)
				}
				composed.Then(mode, step)
			}
			for _, x := range []int{0, 2, -3, math.MaxInt, math.MinInt} {
				if got, want := tc.mode.Apply(composed, vm.IntWord(x)).Int(), tc.want(x, k); got != want {
					t.Fatalf("mode %d x=%d k=%d: got %d want %d", tc.mode, x, k, got, want)
				}
			}
		}
	}
}

func TestMaskAndShift(t *testing.T) {
	for _, k := range []int{0, 1, 31, 32, 63, 64, 65} {
		shift, mode := transformFor(vm.Shl, 0, []vm.Value{{I: k}})
		and, _ := transformFor(vm.And, 0, []vm.Value{{I: 0xff}})
		andNot, _ := transformFor(vm.AndNot, 0, []vm.Value{{I: k}})
		and.Then(Bitwise, andNot)
		for _, x := range []int{-1, 0x5a, math.MinInt, math.MaxInt} {
			if got := mode.Apply(shift, vm.IntWord(x)).Int(); got != x<<k {
				t.Fatal("shift", x, k, got)
			}
			if got := Bitwise.Apply(and, vm.IntWord(x)).Int(); got != x&0xff&^k {
				t.Fatal("mask", x, k, got)
			}
		}
	}
	if _, mode := transformFor(vm.IDiv, 0, []vm.Value{{I: 2}}); mode != None {
		t.Fatal("division loses low bits")
	}
}

func TestExactSum(t *testing.T) {
	add, mode := transformFor(vm.FAdd, 0, []vm.Value{vm.Number(1)})
	sub, _ := transformFor(vm.FSub, 0, []vm.Value{vm.Number(1)})
	sum := mode.Identity()
	sum.Then(mode, add)
	sum.Then(mode, sub)
	for _, bits := range []uint{24, 53} {
		limit := math.Ldexp(1, int(bits))
		if v, ok := sum.ExactSum(limit-2, bits); !ok || v != limit-2 {
			t.Fatal(v, ok)
		}
		for _, x := range []float64{limit - 1, -limit, math.Copysign(0, -1), 0.5, math.NaN(), math.Inf(1)} {
			if _, ok := sum.ExactSum(x, bits); ok {
				t.Fatal("unsafe cancellation", x)
			}
		}
		for _, v := range []float64{0.5, limit, math.NaN(), math.Inf(-1)} {
			step, _ := transformFor(vm.FAdd, 0, []vm.Value{vm.Number(v)})
			step.Then(mode, sum)
			if _, ok := step.ExactSum(0, bits); ok {
				t.Fatal("unsafe step", v)
			}
		}
	}
}
