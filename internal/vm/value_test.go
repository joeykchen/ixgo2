package vm

import (
	"math"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

func TestCompactValue(t *testing.T) {
	if size := unsafe.Sizeof(Value{}); size > 32 {
		t.Fatalf("register size = %d, want at most 32", size)
	}
	for _, bits := range []uint64{0, 1, 1 << 63, 0x7ff0000000000000, 0x7ff80000deadbeef, ^uint64(0)} {
		f := math.Float64frombits(bits)
		v := Number(f)
		if v.Kind() != FloatKind || math.Float64bits(v.Float()) != bits {
			t.Fatalf("float lost bits %x", bits)
		}
		v = Complex(complex(f, math.Float64frombits(^bits)))
		z := v.Complex()
		if v.Kind() != ComplexKind || math.Float64bits(real(z)) != bits || math.Float64bits(imag(z)) != ^bits {
			t.Fatalf("complex lost bits %x", bits)
		}
		v.PutBool(true)
		if v != Boolean(true) {
			t.Fatal("stale payload after boolean write")
		}
		v.PutInt(-1)
		if v != Integer(-1) {
			t.Fatal("stale payload after integer write")
		}
	}
}

func TestTextSurvivesCollection(t *testing.T) {
	var values []Value
	sizes := []int{0, 1, 5, 128, 257, 1 << 16}
	for _, n := range sizes {
		// Keep only interior pointers to transient heap storage.
		values = append(values, Str(strings.Repeat("x", n+1)[1:]))
	}
	runtime.GC()
	for i, n := range sizes {
		if v := values[i]; v.Kind() != TextKind || v.Text() != strings.Repeat("x", n) {
			t.Fatalf("invalid text after GC, length %d", n)
		}
	}
}

func TestCompactValueAllocations(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("complex128 is boxed on 32-bit systems")
	}
	text := strings.Repeat("hello", 256)
	var a, b Value
	n := testing.AllocsPerRun(100, func() {
		a = Str(text)
		b = Complex(complex(float64(len(a.Text())), -42))
	})
	if n != 0 || a.Text() != text || b.Complex() != complex(float64(len(text)), -42) {
		t.Fatalf("scalar round trip allocated %g objects or lost data", n)
	}
}
