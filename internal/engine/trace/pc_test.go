package trace

import (
	"slices"
	"testing"
)

func TestPC(t *testing.T) {
	for _, fn := range []uint16{0, 7, 65534} {
		for _, pc := range []int{-1, 0, 65534} {
			id, instruction := DecodePC(PC(fn, pc))
			if id != int(fn) || instruction != pc {
				t.Fatalf("(%d, %d) decoded as (%d, %d)", fn, pc, id, instruction)
			}
		}
	}
	if fn, _ := DecodePC(PanicPC); fn >= 0 {
		t.Fatal("panic address overlaps a script function")
	}
}

func TestPCOverflow(t *testing.T) {
	for _, pc := range []uintptr{PC(0, 65535), PC(65535, -1), PC(0, -2)} {
		if pc != 0 {
			t.Fatalf("out-of-range position aliases pc %x", pc)
		}
	}
}

func TestPanicHistory(t *testing.T) {
	a, b, c := PC(0, 4), PC(1, 0), PC(2, 8)
	var empty *History
	outer := empty.AddPanic([]uintptr{b, c})
	inner := outer.AddPanic([]uintptr{a})
	want := []uintptr{PanicPC, a, PanicPC, b, c}
	for n := 1; n <= len(want); n++ {
		var got []uintptr
		inner.Walk(func(addr uintptr) bool {
			got = append(got, addr)
			return len(got) < n
		})
		if !slices.Equal(got, want[:n]) {
			t.Fatal(n, got)
		}
	}
}
