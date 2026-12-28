package engine

import (
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestFilteredHooksBeforeProgram(t *testing.T) {
	var instance Instance
	instance.SetFuncHookFor([]string{"run"}, nil, func(DebugInfo) {})
	if !instance.hooks.watches(&Function{Name: "run"}) || instance.hooks.watches(&Function{Name: "other"}) {
		t.Fatal("lost name filter before program installation")
	}
	instance.SetFuncHook(nil, nil)
	if instance.hooks != nil {
		t.Fatal("hooks not cleared")
	}
}

func TestGuardedHandleReturn(t *testing.T) {
	f := Function{FunctionCode: FunctionCode{
		Params: []Kind{PointerKind}, Results: []Kind{AnyKind}, BodyEnd: 4,
		Code: []Instruction{
			{Op: OpReadRef, D: 1, B: 1},
			{Op: OpNilRef, D: 2, A: 1},
			{Op: vm.False, D: 4, A: 2},
			{Op: OpCall, D: 1},
			{Op: OpReturn, D: 1},
		},
	}}
	if path, cost := f.guardedHandle(); len(path) != 1 || path[0] != 1 || cost != 4 {
		t.Fatal(path, cost)
	}
	f.Code[4].D = 2
	if path, _ := f.guardedHandle(); path != nil {
		t.Fatal("returned a different register", path)
	}
	f.Code[1].D, f.Code[2].A, f.Code[4].D = 1, 1, 1
	if path, _ := f.guardedHandle(); path != nil {
		t.Fatal("test overwrote the handle", path)
	}
}

func TestWeakArraySweep(t *testing.T) {
	var q finalizerQueue
	a := make([]byte, 128)
	full := arrayTypes[ByteKind].Weaken(a)
	short := arrayTypes[ByteKind].Weaken(a[:64])
	dead := arrayTypes[ByteKind].Weaken([]byte(nil))
	id := q.arrayID(full)
	q.arrayID(dead)

	// Force a sweep on each miss. Only the new registration needs storage.
	n := testing.AllocsPerRun(100, func() {
		delete(q.arrayIDs, short)
		q.arraySweep = 0
		q.arrayID(short)
	})
	if q.arrayIDs[dead] != nil || q.arrayIDs[full] != id {
		t.Fatal("sweep retained a dead key or replaced a live registration")
	}
	if other := q.arrayIDs[short]; other == nil || other == id {
		t.Fatal("different extents need distinct registrations")
	}
	if n > 1 {
		t.Fatalf("sweep and registration allocated %g times", n)
	}
	runtime.KeepAlive(a)
}

func TestStopCleanupNotification(t *testing.T) {
	q := newFinalizerQueue()
	for id := uint64(1); id <= 3; id++ {
		q.handlers[id] = &Closure{}
	}
	stop := func(id uint64) {
		h := &cleanupHandle{ticket: cleanupTicket{queue: q.handle, id: id}}
		cleanupAdapters["stopCleanup"].Invoke([]Slot{{X: h}}, 0, 0, 0)
	}
	post := func(id uint64) { postCleanup(cleanupTicket{queue: q.handle, id: id}) }

	post(1)
	post(2)
	stop(1)
	if len(q.ready) != 1 || q.ready[0].id != 2 || len(q.wake) != 1 {
		t.Fatal("stopping one cleanup disturbed a pending callback", q.ready)
	}
	stop(2)
	stop(3)
	post(3) // A delayed host callback can still arrive after Stop.
	if len(q.ready) != 0 || len(q.wake) != 0 || len(q.handlers) != 0 {
		t.Fatalf("ready=%d wake=%d handlers=%d", len(q.ready), len(q.wake), len(q.handlers))
	}
}

func TestLoadReferenceViews(t *testing.T) {
	var f Func
	buf := []int{1, 2}
	cell := &storage.Scalar[int]{17}
	root := &Slot{X: Fields{{X: Fields{storage.View(storedArray(buf).Own(buf)), storage.View(cell)}}}}
	ptr := Slot{X: root, I: 1}
	out := Slot{I: 93, X: "old"}
	f.loadRef(&out, &ptr, 1)
	buf[0] = 9
	if out.I != 0 || out.Text() != "" || out.X.([]int)[0] != 1 {
		t.Fatal(out)
	}
	f.loadRef(&out, &ptr, 2)
	if out.I != 17 || out.X != nil {
		t.Fatal(out)
	}
	root.X = Fields{{X: Fields{{I: 4}, {X: &Slot{I: 8}}}}}
	f.loadRef(&out, &ptr, 1)
	if out.I != 4 || out.X != nil {
		t.Fatal(out)
	}
	f.loadRef(&ptr, &ptr, 2)
	if ptr.I != 0 || ptr.X.(*Slot).I != 8 {
		t.Fatal(ptr)
	}
}

// Compare the scheduler's planned code with unpaired VM instructions.
// Run each pair both in one batch and across a budget stop.
func TestMixedStep(t *testing.T) {
	for _, tc := range []struct {
		op   Opcode
		x, y Slot
	}{
		{vm.Move, vm.Str("a"), vm.Str("b")},
		{vm.CopyInt, vm.Integer(-1), vm.Integer(3)},
		{vm.CopyFloat, vm.Number(1.5), vm.Number(0)},
		{vm.CopyBool, vm.Boolean(true), vm.Boolean(false)},
		{vm.IAdd, vm.Integer(-1), vm.Integer(3)},
		{vm.ISub, vm.Integer(-1), vm.Integer(3)},
		{vm.True, vm.Boolean(true), Slot{}},
		{vm.False, vm.Boolean(true), Slot{}},
	} {
		plain := [...]Instruction{{Op: tc.op, D: 2, B: 1}, {Op: vm.Zero}, {Op: vm.Zero}}
		isCopy := tc.op <= vm.CopyBool
		if isCopy {
			plain[0].B = 0
			plain[1] = Instruction{Op: tc.op, D: 2, A: 1}
		}
		planned := plain
		vm.PlanCopies(planned[:])
		var fn Function
		fn.Size, fn.Code = 3, planned[:]
		for _, steps := range [][]int{{1, 1}, {2}} {
			regs := [3]Slot{tc.x, tc.y, vm.Str("stale")}
			want := regs
			var f Func
			f.state.Instance = &Instance{}
			f.state.Regs = regs[:]
			f.state.Push(&fn, 0, 0)
			pc := 0
			for _, budget := range steps {
				left, remaining := budget, budget
				pc = vm.RunValues(plain[:], want[:], pc, &left)
				if err := ExecuteBatch(&f, &remaining, nil, nil); err != ErrBudget ||
					f.state.Frames[0].PC != pc || remaining != left || regs != want {
					t.Fatalf("op %d budget %d: %v pc=%d/%d left=%d/%d regs=%v want %v", tc.op, budget, err, f.state.Frames[0].PC, pc, remaining, left, regs, want)
				}
			}
		}
	}
}

// QueueCleanup injects a ready cleanup at a precise budget boundary.
func QueueCleanup(f *Func) {
	q := newFinalizerQueue()
	f.state.Instance.finalizers = q
	q.handlers[1] = &Closure{Fn: f.state.Entry}
	q.post(gcCallback{id: 1})
}

func TestMethodReceiverLiveness(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after Instruction
		want          bool
	}{
		{"dead", Instruction{Op: vm.Move}, Instruction{Op: OpReturn}, true},
		{"address", Instruction{Op: OpLocalAddr, A: 1}, Instruction{Op: OpReturn}, false},
		{"read", Instruction{Op: vm.Move}, Instruction{Op: vm.Move, A: 1}, false},
		{"loop", Instruction{Op: vm.Move, A: 1}, Instruction{Op: vm.Jump, D: 0}, false},
	} {
		var fn Function
		fn.Size = 4
		fn.Code = []Instruction{tc.before, {Op: OpResolveMethod, D: 2, A: 1, B: 3}, {Op: OpIndirect, D: 0, A: 2, B: 1}, tc.after}
		fn.planLocalOps()
		if got := fn.ExecutionCode()[1].Op == OpMethodCall; got != tc.want || fn.Code[1].Op != OpResolveMethod {
			t.Errorf("%s: planned=%t, original=%v", tc.name, got, fn.Code[1])
		}
	}
}

// A projection miss before a view read must refund the guard only once.
// The view cannot be borrowed, so the call needs a copied window.
func TestProjectionRefundOnViewFallback(t *testing.T) {
	var f Func
	f.state.Instance = &Instance{program: newProgram(Code{})}
	f.state.Regs = make([]Slot, 4)
	h := Adapt(func(x any, y, z int) bool { return x.(int)+y+z == 42 })
	var fn Function
	fn.Size, fn.Results = 4, []Kind{Boolean}
	fn.Calls = []NativeCall{{Invoke: h.Call}}
	p := newHostLeaf(&fn, 3+projectionHit)
	p.Bound, p.hostPC, p.result = h.Binding, 3, 3
	p.args = []hostOperand{{guard: new(DynamicType)}, {src: 1, dst: 1, pc: 1}, {src: 2, dst: 2}}
	p.finalizeFast()
	if p.mode != adapterGeneric {
		t.Fatal("a guard before a fallible read must use the copy window")
	}
	args := []Slot{{X: 1}, {X: storage.NewView(&storage.Scalar[int]{40})}, {I: 1}, {}}
	pc, left := 0, 0
	p.invoke(&f, 0, args, args, 3, &pc, &left, nil)
	if pc != p.hostPC || left != projectionHit-projectionMiss || !args[3].Bool() {
		t.Fatal(pc, left, args[3])
	}
}
