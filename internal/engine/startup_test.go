package engine

import (
	"go/token"
	"io"
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestRejectedCallPlansDoNotAllocate(t *testing.T) {
	// A field copy passes the initial signature filters of all three planners.
	fn := new(Function)
	fn.Params = []Kind{PointerKind, AnyKind}
	fn.Size, fn.BodyEnd = 3, 2
	fn.Code = []Instruction{{Op: OpReadRef, D: 2, B: 1}, {Op: OpWriteRef, A: 2, B: 2}, {Op: OpReturn}}
	if got := testing.AllocsPerRun(100, func() {
		if fn.planHostLeaf() != nil || fn.planFieldSetter() != nil || fn.planReturnGuard() != nil {
			t.Fatal("unexpected specialization")
		}
	}); got != 0 {
		t.Fatalf("rejected call plans: %g allocations", got)
	}
}

func TestHandleBoxCaches(t *testing.T) {
	f := new(Func)
	i := DynamicType{Kind: Integer, Native: true}
	n := DynamicType{Kind: Floating, Native: true}
	i.boxNativeScalar(f, Slot{I: -128})
	n.boxNativeScalar(f, vm.Number(255))
	if f.state.intBoxCache != nil || f.state.floatBoxCache != nil {
		t.Fatal("small values allocated a private cache")
	}
	for _, bits := range []uint64{1 << 63, 0, 0x7ff8000000000001, 0x7ff8000000000002} {
		v := vm.Number(math.Float64frombits(bits))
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
		if i.boxNativeScalar(f, Slot{I: -1024}).X.(int) != -1024 || n.boxNativeScalar(f, vm.Number(1.25)).X.(float64) != 1.25 {
			t.Fatal("wrong cache hit")
		}
	}); got != 0 {
		t.Fatalf("warmed caches: %g allocations", got)
	}
}

func TestHandleScratchLifetime(t *testing.T) {
	f := new(Func)
	plain := Slot{I: 42}
	value := borrowField(f, &plain)
	f.state.hostScratch.release()
	if value != &plain || plain.I != 42 || f.state.hostScratch != nil {
		t.Fatal("borrowed operand was copied or cleared")
	}
	view := storage.View(&storage.Scalar[int]{42})
	if n := testing.AllocsPerRun(100, func() {
		p := borrowField(f, &view)
		if p == &view || p.I != 42 {
			t.Fatal("missing projected value")
		}
		f.state.hostScratch.release()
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
	plan.hostPC, plan.result = 1, 2
	plan.args = []hostOperand{{unboxField: 1}, {src: 1, dst: 1}}
	plan.store = hostOperand{src: 2, pc: 2}
	target.HostLeaf, target.FastKind = &plan, fastHostLeaf
	fail := true
	call := func(out, x, y *Slot) {
		if x.X != field.value || y.Text() != "borrowed" {
			t.Fatal("bad host arguments")
		}
		*out = *x
		if fail {
			panic("adapter")
		}
	}
	for _, binding := range []hostBinding{
		{Pair: call},
		{invoke: func(c CallFrame) { call(&c.regs[2], &c.regs[0], &c.regs[1]) }},
	} {
		plan.Bound, fail = &binding, true
		plan.finalizeFast()
		f := NewFunc(&Instance{program: mod, elideReady: true}, caller)
		f.state.Regs = make([]Slot, caller.Size+target.Size)
		regs := f.state.Regs
		var result Slot
		args := []Slot{{X: Fields{view}}, vm.Str("borrowed"), {X: &result}}
		copy(regs, args)
		f.pushEntry()
		left := 8
		if err := ExecuteBatch(f, &left, nil, nil); err != nil || len(f.state.Frames) != 2 ||
			f.state.Frames[1].fault == nil || f.state.Frames[1].fault.value != "adapter" {
			t.Fatal("host fault did not reach its frame", err)
		}
		check := func() {
			if s := f.state.hostScratch; s == nil || *s != (hostScratch{}) {
				t.Fatal("adapter retained scratch references")
			}
			if regs[1].Text() != "borrowed" || regs[0].X.(Fields)[0] != view {
				t.Fatal("adapter cleared borrowed storage")
			}
		}
		check()
		// The next invocation can reuse the same window for a successful store.
		f.discard()
		fail = false
		copy(regs, args)
		f.pushEntry()
		if n := testing.AllocsPerRun(100, func() {
			result = Slot{}
			f.state.Frames[0].PC = 0
			left := 1 + plan.cost
			if err := ExecuteBatch(f, &left, nil, nil); err != ErrBudget || result.X != field.value {
				t.Fatal("bad adapter result", err)
			}
			check()
		}); n != 0 {
			t.Fatalf("warmed adapter: %g allocations", n)
		}
	}
}

func testProcessConfig() InstanceConfig {
	return InstanceConfig{
		Args: []string{"app"}, Env: map[string]string{"K": "v"}, Stdout: io.Discard,
	}
}

func TestInstanceProcessStorage(t *testing.T) {
	p := newProgram(Code{})
	empty := map[string]string{}
	for _, c := range []InstanceConfig{
		{PrintToStdout: true}, {Stdout: io.Discard},
		{Env: empty}, {Stdout: io.Discard, Env: empty},
		{LookupEnv: func(string) (string, bool) { return "", false }},
	} {
		n := testing.AllocsPerRun(50, func() {
			i, err := p.Instantiate(c)
			if err != nil || (i.process == nil) != (c.Stdout == nil && c.LookupEnv == nil) || i.printToStdout != c.PrintToStdout {
				t.Fatal("unexpected process configuration", err)
			}
		})
		if n != 1 {
			t.Fatalf("got %g allocations, want one instance allocation", n)
		}
	}

	i, err := p.Instantiate(testProcessConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	if i.process.args != nil || i.process.env != nil || i.process.output[0] != io.Discard {
		t.Fatal("initialization should release the process snapshot and retain streams")
	}
}

func BenchmarkInstantiate(b *testing.B) {
	p := newProgram(Code{})
	bench := func(config InstanceConfig) func(*testing.B) {
		return func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.Instantiate(config); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	empty := map[string]string{}
	b.Run("Default", bench(InstanceConfig{}))
	b.Run("Streams", bench(InstanceConfig{Stdout: io.Discard}))
	b.Run("EmptyEnv", bench(InstanceConfig{Env: empty}))
	b.Run("StreamsEmptyEnv", bench(InstanceConfig{Stdout: io.Discard, Env: empty}))
	b.Run("Process", bench(testProcessConfig()))
}
