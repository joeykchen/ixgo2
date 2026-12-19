package upstream

import (
	"fmt"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Keep the original result slices alive. Copying their elements here would
// hide an overwritten tuple when a bound function reuses its registers.
type retainedTuple struct {
	ref ixgo.Tuple
	out []x.Value
}

func (v retainedTuple) check(t *testing.T, name string, a, b int) {
	t.Helper()
	if len(v.ref) != 2 || len(v.out) != 2 {
		t.Fatalf("%s: invalid tuple %v", name, v)
	}
	for j, want := range [2]int{a, b} {
		if v.ref[j] != want || v.out[j].Interface() != want {
			t.Fatalf("%s[%d] ixgo %v ixgo2 %v want %d", name, j, v.ref[j], v.out[j], want)
		}
	}
}

func TestReplayTupleLifetime(t *testing.T) {
	src := symbolSource(t, "tuple_test.go", "tupleSource")
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	ctx.SetLeastCallForEnablePool(0)
	ref := loadContext(t, ctx, src)
	p := symbolProgram(t, "tuple.go", src)
	for loaded, q := range []*x.Program{p, cachedProgram(t, p)} {
		for _, budget := range []int{limit, 1} {
			t.Run(fmt.Sprintf("loaded=%t/budget=%d", loaded != 0, budget), func(t *testing.T) {
				checkTupleLifetime(t, ref, q, budget)
			})
		}
	}
}

func checkTupleLifetime(t *testing.T, ref *ixgo.Interp, p *x.Program, budget int) {
	bind := func(name string) func(int) retainedTuple {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		return func(n int) retainedTuple {
			r, refErr := ref.RunFunc(name, n)
			v, err := invoke(f, budget, x.Int(n))
			tuple, _ := r.(ixgo.Tuple)
			out := v.Results()
			if refErr != nil || err != nil {
				t.Errorf("%s(%d) ixgo %v %v ixgo2 %v %v", name, n, r, refErr, out, err)
			}
			return retainedTuple{tuple, out}
		}
	}

	for _, tc := range []struct {
		name                 string
		first, later, second int
	}{
		{"Pair", 11, 23, 24},
		{"Recursive", 31, 42, 43},
		{"Recovering", 11, -1, -2},
		{"EnvPair", 11, 23, 24},
	} {
		run := bind(tc.name)
		run(tc.first).check(t, tc.name, tc.first, tc.first+1)
		held := run(tc.first)
		held.check(t, tc.name, tc.first, tc.first+1)
		run(tc.later).check(t, tc.name, tc.later, tc.second)
		held.check(t, tc.name, tc.first, tc.first+1)
	}

	capture := bind("Capture")
	var saved [64]retainedTuple
	for n := range saved {
		saved[n] = capture(n)
	}
	for n, tuple := range saved {
		if len(tuple.ref) != 2 || len(tuple.out) != 2 {
			t.Fatalf("Capture(%d): invalid tuple %v", n, tuple)
		}
		for j, v := range tuple.out {
			want := tuple.ref[j].(func() int)()
			got, err := invoke(v.Func(), budget)
			if err != nil || got.Interface() != want || want != n+j {
				t.Fatalf("Capture(%d)[%d] ixgo %d ixgo2 %v %v", n, j, want, got, err)
			}
		}
	}

	// Share only the immutable program. Each worker reuses its own bound stack.
	const workers, calls = 4, 40
	var values [workers * calls]retainedTuple
	var wg sync.WaitGroup
	var runs [workers]func(int) retainedTuple
	for i := range runs {
		runs[i] = bind("PairCalls")
	}
	runs[0](0).check(t, "PairCalls", 1, 3)
	for worker, run := range runs {
		wg.Go(func() {
			for n := worker * calls; n < (worker+1)*calls; n++ {
				values[n] = run(n)
			}
		})
	}
	wg.Wait()
	for n, v := range values {
		v.check(t, "PairCalls", 2*n+1, 2*n+3)
	}
}
