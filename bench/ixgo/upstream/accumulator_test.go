package upstream

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	x "github.com/joeykchen/ixgo2/runtime"
)

// Each side gets its own storage and the original pointer arguments.
// Check writes independently of the function's (usually empty) result.
func checkWrite[T x.Scalar](p instructionPair, name string, start, want T, args func(*T) []x.Value) {
	p.t.Helper()
	a, b := start, start
	p.run(name, nativeArgs(args(&a))...)
	p.call(name, args(&b)...)
	if a != want || b != want {
		p.t.Fatalf("%s budget %d: ixgo=%v ixgo2=%v want=%v", name, p.budget, a, b, want)
	}
}

func TestReplayAccumulators(t *testing.T) {
	report := scanCorpus(t)
	check := func(test string, fn func(instructionPair)) {
		t.Run(test, func(t *testing.T) {
			src := scriptsFor(report, "interp_memo_test.go", "TestInterpreter"+test, "main")
			if len(src) != 1 {
				t.Fatalf("got %d scripts", len(src))
			}
			compareCalls(t, src[0], "", fn)
		})
	}
	check("AccumulatorOverlap", func(p instructionPair) {
		// Both addresses belong to one allocation. A write to p changes
		// the value loaded starting one byte later on the next call to leaf.
		a, b := new([3]int64), new([3]int64)
		a[0], b[0] = 252, 252
		alias := func(s *[3]int64) *int64 { return (*int64)(unsafe.Add(unsafe.Pointer(&s[0]), 1)) }
		p.run("root", int64(0), alias(a), &a[2], &a[0])
		p.call("root", x.Int64(0), x.Pointer(alias(b)), x.Pointer(&b[2]), x.Pointer(&b[0]))
		if *a != *b || a[0] == 252 {
			p.t.Fatal(*a, *b)
		}
	})
	check("AccumulatorUint8Overflow", func(p instructionPair) {
		checkWrite(p, "f", uint8(250), 138, func(out *uint8) []x.Value {
			return []x.Value{x.Byte(12), x.Pointer(new(uint8)), x.Pointer(new(uint8)), x.Pointer(out)}
		})
		p.panic("f", "f", "nil pointer", []any{uint8(0), new(uint8), new(uint8), (*uint8)(nil)}, x.Byte(0), x.Pointer(new(uint8)), x.Pointer(new(uint8)), x.Pointer[uint8](nil))
	})
	check("AccumulatorGeneralSignatures", func(p instructionPair) {
		checkWrite(p, "sum", 7, 617, func(out *int) []x.Value { return []x.Value{x.Pointer(out), x.Int(15)} })
		checkWrite(p, "weighted", 7, 1837, func(out *int) []x.Value { return []x.Value{x.Int(15), x.Pointer(out), x.Int(3)} })
		checkWrite(p, "widths", int64(7), 274, func(out *int64) []x.Value { return []x.Value{x.Pointer(out), x.Int(10), x.Int64(3)} })
		checkWrite(p, "outer", 7, 21, func(out *int) []x.Value { return []x.Value{x.Int(5), x.Pointer(out), x.Int(9)} })
		checkWrite(p, "mixed", 7, 164, func(out *int) []x.Value {
			return []x.Value{x.Pointer(new(1)), x.Int(10), x.Pointer(out), x.Int8(-2), x.Pointer(new(2))}
		})
	})
	check("AccumulatorGeneralPointerInputs", func(p instructionPair) {
		checkWrite(p, "many", 7, 1981, func(out *int) []x.Value {
			return []x.Value{x.Pointer(new(1)), x.Int(12), x.Pointer(out), x.Pointer(new(2)), x.Pointer(new(3)), x.Int(4)}
		})
	})
	check("StateFloatSpecials", checkStateFloatSpecials)
	check("StateAliasing", checkStateAliasing)
	check("AccumulatorCacheBound", checkAccumulatorCacheBound)
}

func checkStateFloatSpecials(p instructionPair) {
	zero := math.Copysign(0, -1)
	for _, v := range []float64{0, zero, math.Inf(1), math.Inf(-1), math.Float64frombits(0x7ff8000000000001)} {
		a, b := zero, zero
		p.run("root", v, &a)
		p.call("root", x.Float(v), x.Pointer(&b))
		if math.Float64bits(a) != math.Float64bits(b) {
			p.t.Fatalf("input=%x ixgo=%x ixgo2=%x", math.Float64bits(v), math.Float64bits(a), math.Float64bits(b))
		}
	}
}

func checkStateAliasing(p instructionPair) {
	checkWrite(p, "f", 2, 65536, func(out *int) []x.Value { return []x.Value{x.Int(2), x.Pointer(out), x.Pointer(out)} })
}

func checkAccumulatorCacheBound(p instructionPair) {
	// Both upstream test versions call f with 4097. The private cache
	// layout is not observable through RunFunc.
	checkWrite(p, "f", 0, 1, func(out *int) []x.Value { return []x.Value{x.Int(4097), x.Pointer(out)} })
}

// Replay TestInterpreterAccumulator directly from its file. Each call sees
// separate caller storage, with dst aliasing that side's first or second input.
func TestReplayRecursiveAccumulators(t *testing.T) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT to select the accumulator fixture")
	}
	src, err := os.ReadFile(filepath.Join(root, "testdata", "fibish", "uglyfib.go"))
	if err != nil {
		t.Fatal(err)
	}
	compareCalls(t, string(src), "", func(p instructionPair) {
		for _, name := range []string{"f", "g", "h", "k"} {
			for n := 0; n <= 16; n++ {
				for dst := 0; dst < 3; dst++ {
					if dst != 0 && n > 3 {
						break
					}
					// Index 0 is the result, indices 1 and 2 are the recursive inputs.
					a := [3]int{math.MaxInt - 3, n - 1, n - 2}
					if dst != 0 {
						a[dst] = -1
					}
					b := a
					p.run(name, n, &a[1], &a[2], &a[dst])
					p.call(name, x.Int(n), x.Pointer(&b[1]), x.Pointer(&b[2]), x.Pointer(&b[dst]))
					if a != b {
						t.Fatalf("%s(%d) dst=%d budget=%d ixgo=%v ixgo2=%v", name, n, dst, p.budget, a, b)
					}
				}
			}
			nilInt := x.Pointer[int](nil)
			checkWrite(p, name, 7, 8, func(out *int) []x.Value {
				return []x.Value{x.Int(1), nilInt, nilInt, x.Pointer(out)}
			})
			for range 2 {
				var a, b [2]int
				p.panic(name, name, "nil pointer", []any{3, (*int)(nil), &a[0], &a[1]}, x.Int(3), nilInt, x.Pointer(&b[0]), x.Pointer(&b[1]))
				if a != b {
					t.Fatalf("%s writes before panic: ixgo=%v ixgo2=%v", name, a, b)
				}
			}
		}
	})
}
