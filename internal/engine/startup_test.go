package engine

import (
	"math"
	"testing"
)

func TestHandleBoxCaches(t *testing.T) {
	f := new(Func)
	i := DynamicType{Kind: Integer, Native: true}
	n := DynamicType{Kind: Floating, Native: true}
	i.boxNativeScalar(f, Slot{I: -128})
	n.boxNativeScalar(f, Slot{F: 255})
	if f.state.intBoxCache != nil || f.state.floatBoxCache != nil {
		t.Fatal("small values allocated a private cache")
	}
	for _, bits := range []uint64{1 << 63, 0, 0x7ff8000000000001, 0x7ff8000000000002} {
		v := Slot{F: math.Float64frombits(bits)}
		for _, result := range []Slot{n.box(nil, v), n.boxNativeScalar(f, v)} {
			if math.Float64bits(result.X.(float64)) != bits {
				t.Errorf("lost floating bits %x", bits)
			}
		}
	}
	if f.state.intBoxCache != nil {
		t.Fatal("float allocated integer cache")
	}
	if got := testing.AllocsPerRun(100, func() {
		if i.boxNativeScalar(f, Slot{I: -1024}).X.(int) != -1024 || n.boxNativeScalar(f, Slot{F: 1.25}).X.(float64) != 1.25 {
			t.Fatal("wrong cache hit")
		}
	}); got != 0 {
		t.Fatalf("warmed caches: %g allocations", got)
	}
}
