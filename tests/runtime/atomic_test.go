package runtime_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestAtomicTasks(t *testing.T) {
	p := ixgotest.Compile(t, `import ("sync"; "sync/atomic")
	func run() bool {
		var sum atomic.Int64
		var raw uint32
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				for range 100 {
					sum.Add(1)
					atomic.AddUint32(&raw, 1)
				}
			})
		}
		wg.Wait()
		return raw == 1000 && sum.Load() == 1000
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestAtomicBoolAndPointer(t *testing.T) {
	p := ixgotest.Compile(t, `import ("sync/atomic"; "unsafe")
	func run() bool {
		var flag atomic.Bool
		if unsafe.Sizeof(flag) != 4 || flag.Load() || !flag.CompareAndSwap(false, true) {
			return false
		}
		if !flag.Swap(false) || flag.Load() { return false }
		flag.Store(true)
		var p atomic.Pointer[string]
		x, y := "x", "y"
		if !p.CompareAndSwap(nil, &x) || p.CompareAndSwap(nil, &y) { return false }
		return flag.Load() && p.Swap(&y) == &x && *p.Load() == "y"
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestAtomicIntegers(t *testing.T) {
	const src = `import "sync/atomic"
	func run() bool {
		const hi, lo word = MAX, MIN
		var v atomic.Word
		if v.Load() != 0 { return false }
		v.Store(7)
		if v.CompareAndSwap(2, 1) || !v.CompareAndSwap(7, 12) { return false }
		if v.And(10) != 12 || v.Or(1) != 8 || v.Swap(hi) != 9 { return false }
		add := (*atomic.Word).Add
		if add(&v, 1) != lo || v.Load() != lo { return false }

		var raw word
		atomic.StoreWord(&raw, hi)
		f := atomic.AddWord
		if f(&raw, 1) != lo || atomic.LoadWord(&raw) != lo { return false }
		if atomic.SwapWord(&raw, 7) != lo || !atomic.CompareAndSwapWord(&raw, 7, 12) { return false }
		return atomic.AndWord(&raw, 10) == 12 && atomic.OrWord(&raw, 1) == 8 && raw == 9
	}`
	for _, tc := range []struct{ name, max, min string }{
		{"Int32", "1<<31 - 1", "-1<<31"},
		{"Int64", "1<<63 - 1", "-1<<63"},
		{"Uint32", "^uint32(0)", "0"},
		{"Uint64", "^uint64(0)", "0"},
		{"Uintptr", "^uintptr(0)", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repl := strings.NewReplacer("Word", tc.name, "word", strings.ToLower(tc.name), "MAX", tc.max, "MIN", tc.min)
			p := ixgotest.Compile(t, repl.Replace(src), nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

func TestAtomicValue(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync/atomic"
	type ID int
	func panics(f func()) (v any) {
		defer func(){ v = recover() }()
		f()
		return nil
	}
	func run() bool {
		var v atomic.Value
		if v.Load() != nil || v.CompareAndSwap(1, 2) { return false }
		if !v.CompareAndSwap(nil, ID(1)) || v.Swap(ID(2)) != ID(1) { return false }
		if v.CompareAndSwap(nil, ID(3)) || !v.CompareAndSwap(ID(2), ID(3)) { return false }
		if panics(func(){v.Store(1)}) != "sync/atomic: store of inconsistently typed value into Value" { return false }
		if panics(func(){v.Swap(nil)}) != "sync/atomic: swap of nil value into Value" { return false }
		if panics(func(){v.CompareAndSwap(ID(3), 4)}) != "sync/atomic: compare and swap of inconsistently typed values" { return false }
		var ptr atomic.Value
		var n *int
		ptr.Store(n)
		if ptr.Load() == nil || !ptr.CompareAndSwap(n, new(int)) { return false }
		var s atomic.Value
		s.Store([]int{1})
		return panics(func(){s.CompareAndSwap([]int{1}, []int{2})}) != nil && v.Load() == ID(3)
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
