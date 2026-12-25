package engine

import (
	"go/token"
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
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

func TestHandleScratchLifetime(t *testing.T) {
	f := new(Func)
	plain := Slot{I: 42}
	value, copied := borrowField(f, &plain, 0)
	releaseOperand(value, copied)
	if copied || value != &plain || plain.I != 42 || f.state.hostScratch != nil {
		t.Fatal("borrowed operand was copied or cleared")
	}
	view := storage.View(&storage.Scalar[int]{42})
	if n := testing.AllocsPerRun(100, func() {
		p, owned := borrowField(f, &view, 1)
		if !owned || p.I != 42 {
			t.Fatal("missing projected value")
		}
		releaseOperand(p, owned)
		if p.I != 0 {
			t.Fatal("stale projected value")
		}
	}); n != 0 {
		t.Fatalf("warmed scratch: %g allocations", n)
	}
	if err := f.Release(); err != nil || f.state.hostScratch != nil {
		t.Fatal("release retained scratch", err)
	}
}

// A projected record field can be a live storage view. Both the materialized
// argument and a fused store's pending result belong to the adapter.
func TestHostScratchUnwind(t *testing.T) {
	field := &valueCell[any]{value: new(int)}
	view := storage.View(field)
	target, caller := new(Function), new(Function)
	target.Size, caller.Size = 3, 3
	target.Code = []Instruction{{Op: vm.Host}, {Op: OpWriteRef}, {Op: OpUnwind}}
	target.Locations = []token.Pos{1}
	caller.Code = []Instruction{{Op: OpCall}}
	mod := newProgram(Code{Funcs: []*Function{target}})
	caller.Module, target.Module = mod, mod
	plan := newHostLeaf(target, 3)
	plan.hostPC = 1
	plan.args = []hostOperand{{unboxField: 1}, {src: 1}}
	plan.store = hostOperand{src: 2, pc: 2}
	plan.Bound = &hostBinding{Pair: func(out, x, y *Slot) {
		if x.X != field.value || y.Text != "borrowed" {
			t.Fatal("bad host arguments")
		}
		*out = *x
		panic("adapter")
	}}
	target.HostLeaf, target.FastKind = &plan, fastHostLeaf
	f := NewFunc(&Instance{program: mod, elideReady: true}, caller)
	f.state.Regs = make([]Slot, caller.Size+target.Size)
	f.state.Regs[0].X, f.state.Regs[1].Text = Fields{view}, "borrowed"
	f.pushEntry()
	left := 8
	if err := ExecuteBatch(f, &left, nil, nil); err != nil || len(f.state.Frames) != 2 || f.state.Frames[1].fault.value != "adapter" {
		t.Fatal("host fault did not reach its frame", err)
	}
	if s := f.state.hostScratch; s == nil || *s != (hostScratch{}) {
		t.Fatal("adapter retained scratch references after panic")
	}
	if f.state.Regs[1].Text != "borrowed" || f.state.Regs[0].X.(Fields)[0] != view {
		t.Fatal("adapter cleared borrowed storage")
	}
}
