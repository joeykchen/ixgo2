package stdlib_test

import (
	"context"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func checkFinalizerCall(t *testing.T, f *x.Func, budget, want int) {
	t.Helper()
	f.Budget = budget
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	v, err := f.CallContext(ctx)
	for err == x.ErrBudget {
		v, err = f.ResumeContext(ctx)
	}
	if err != nil || v.Int() != want {
		t.Fatalf("budget %d: got %v, %v; want %d", budget, v, err, want)
	}
}

func TestFinalizerLifetime(t *testing.T) {
	p := ixgotest.Compile(t, `
	import (
		"factory"
		"runtime"
	)

	var signal = make(chan int)

	func build(n int) {
		p := factory.New()
		*p = n
		runtime.SetFinalizer(p, func(*int) { panic("obsolete callback") })
		runtime.SetFinalizer(p, nil)
		runtime.SetFinalizer(p, func(v *int) { signal <- *v })
	}
	func collect() int { runtime.GC(); return <-signal }`, x.Bindings{"factory": x.SourcePackage{"new.go": "package factory;func New()*int{return new(int)}"}})
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	ixgotest.Invoke(t, a, "build", x.Int(17))
	ixgotest.Invoke(t, b, "build", x.Int(39))
	for _, tc := range []struct {
		inst *x.Instance
		want int
	}{{b, 39}, {a, 17}} {
		checkFinalizerCall(t, ixgotest.Bind(t, tc.inst, "collect"), 1, tc.want)
	}
}

func TestFinalizerCapturedLocal(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"

	var done = make(chan int, 1)
	func capture() func() *func() int {
		value := func() int { return 1 }
		address := func() *func() int { return &value }
		runtime.SetFinalizer(&value, func(p *func() int) { done <- (*p)() })
		value = func() int { return 42 }
		if address() != &value { panic("changed address") }
		return address
	}
	func run() int {
		address := capture()
		runtime.GC()
		select {
		case <-done: panic("live capture")
		default:
		}
		if (*address())() != 42 { panic("stale capture") }
		runtime.GC()
		return <-done
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		checkFinalizerCall(t, ixgotest.Func(t, prog, "run"), 1, 42)
	}
}

func TestFinalizerUintptrArgument(t *testing.T) {
	p := ixgotest.Compile(t, `
    import ("runtime"; "unsafe")
    var done = make(chan int, 1)
    func makePointer() unsafe.Pointer {
        x := 42
        runtime.SetFinalizer(&x, func(p *int) { done <- *p })
        return unsafe.Pointer(&x)
    }
    func use(n uintptr) int {
        runtime.GC()
        if n == 0 || len(done) != 0 { panic("lost argument") }
        return 0
    }
    func collect() int { runtime.GC(); return <-done }
    func run() int { return use(uintptr(makePointer())) + collect() }
    `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		checkFinalizerCall(t, ixgotest.Func(t, prog, "run"), 1, 42)
	}
}

func TestFinalizerBacking(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"

	var hold []byte
	var result = make(chan *[128]byte, 1)

	func setup() {
		p := new([128]byte)
		runtime.SetFinalizer(p, func(q *[128]byte) { result <- q })
		hold = p[10:]
	}
	func run() int {
		setup()
		runtime.GC()
		select {
		case <-result:
			panic("premature callback")
		default:
		}
		hold[4] = 87
		hold = nil
		runtime.GC()
		p := <-result
		return int(p[14])
	}`, nil)
	checkFinalizerCall(t, ixgotest.Func(t, p, "run"), 100000, 87)
}

// The caller's aggregate and argument window can die during the call.
// The slice and the resurrected pointer must still delay cleanup.
func TestFinalizerLastUse(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"
	type block [8]int64
	type holder struct { p *block }
	var done = make(chan *block, 1)
	var cleaned = make(chan int, 1)
	func setup() (h holder) {
		h.p = new(block)
		h.p[4] = 41
		runtime.AddCleanup(h.p, func(n int) { cleaned <- n }, 42)
		runtime.SetFinalizer(h.p, func(p *block) (int, [32]int) {
			if p[4] != 42 { panic("premature finalizer") }
			done <- p
			return 7, [32]int{}
		})
		return
	}
	func use(h *holder) {
		view := h.p[2:]
		runtime.GC()
		view[2]++
		runtime.GC()
		p := <-done
		runtime.GC()
		select {
		case <-cleaned:
			panic("cleanup before last use")
		default:
		}
		p[4]++
		if p[4] != 43 { panic("lost backing array") }
	}
	func run() int {
		h := setup()
		use(&h)
		runtime.GC()
		return <-cleaned
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, budget := range []int{1, 100000} {
			checkFinalizerCall(t, ixgotest.Func(t, prog, "run"), budget, 42)
		}
	}
}

func TestFinalizerRegistrationGuards(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"

	var global int

	func done(*int) {}
	func rejects(n int) (failed bool) {
		defer func() { failed = recover() != nil }()
		switch n {
		case 0:
			runtime.SetFinalizer(&global, done)
		case 1:
			runtime.SetFinalizer((*int)(nil), done)
		case 2:
			p := new(int)
			runtime.SetFinalizer(p, done)
			runtime.SetFinalizer(p, done)
		case 3:
			p := new(struct{ v int })
			runtime.SetFinalizer(&p.v, done)
		case 4:
			p := new([128]byte)
			fn := func(*[128]byte) {}
			runtime.SetFinalizer(p, fn)
			runtime.SetFinalizer(p, fn)
		case 5:
			p := new([0]byte)
			runtime.SetFinalizer(p, func(*[0]byte) {})
		case 6:
			runtime.SetFinalizer(new([8]int), func(*[8]uint) {})
		case 7:
			runtime.SetFinalizer((*[8]int)(make([]int, 8)), func(*[8]int) {})
		case 8:
			runtime.SetFinalizer(new(int), func(...*int) {})
		case 9:
			runtime.SetFinalizer(new(int), func(*int, *int) {})
		case 10:
			runtime.SetFinalizer(new(int), 42)
		}
		return
	}`, nil)
	for n := range 11 {
		f := ixgotest.Func(t, p, "rejects")
		if !ixgotest.Call(t, f, x.Int(n)).Bool() {
			t.Fatalf("unsafe registration %d accepted", n)
		}
	}
}

func TestFinalizerTypedNil(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"
	func run() (registered bool) {
		p := new(int)
		var fn func(*int) int
		runtime.SetFinalizer(p, fn)
		defer func() {
			registered = recover() != nil
			runtime.SetFinalizer(p, nil)
		}()
		runtime.SetFinalizer(p, func(*int){})
		return
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestFinalizerCancel(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"

	var count int

	func allocate() {
		p := new(int)
		runtime.SetFinalizer(p, func(*int) {
			for {
				count++
			}
		})
	}
	func run()      { allocate(); runtime.GC(); select {} }
	func read() int { return count }`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 1
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err := f.CallContext(ctx)
	for err == x.ErrBudget {
		n, _ := i.Global("count")
		if n.Int() > 0 {
			break
		}
		_, err = f.ResumeContext(ctx)
	}
	if err != x.ErrBudget {
		t.Fatal(err)
	}
	if err = f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Resume(); err != x.ErrIdle {
		t.Fatal(err)
	}
	if n := ixgotest.Invoke(t, i, "read").Int(); n != 1 {
		t.Fatal(n)
	}
}

// Dropping a register must not clear the cell shared with a parked worker.
// After the worker's last read, neither frame should retain the object.
func TestFinalizerCapturedLiteral(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"

	type item struct { n int }
	func (p *item) read() int { return p.n }
	func run() int {
		ready := make(chan int)
		release := make(chan bool)
		exited := make(chan bool)
		collected := make(chan int)
		p := &item{n: 7}
		runtime.SetFinalizer(p, func(q *item) { collected <- q.n })
		go func() {
			p.n++
			n := p.read()
			ready <- n
			<-release
			close(exited)
		}()
		before := <-ready
		runtime.GC()
		after := <-collected
		close(release)
		<-exited
		return before*10 + after
	}`, nil)
	for _, budget := range []int{1, 100000} {
		checkFinalizerCall(t, ixgotest.Func(t, p, "run"), budget, 88)
	}
}

func TestFinalizerSharedLiteral(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"
	type item struct{ n int }
	func (p *item) read() int { return p.n }
	func setup() (func() int, func() int) {
		items := []*item{{n: 42}}
		p := items[0]
		runtime.SetFinalizer(p, func(*item){panic("live")})
		return p.read, func() int { p.n++; return p.n }
	}
	func run() int {
		read, inc := setup()
		runtime.GC()
		a := inc()
		runtime.GC()
		return a + read() + inc()
	}`, nil)
	ixgotest.CheckScheduled(t, p, 130)
}

func TestFinalizerStringArray(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "runtime"
	type block [9]string
	var done = make(chan *block, 1)
	func setup() {
		a := new(block)
		a[8] = string([]byte{'l','i','v','e'})
		runtime.SetFinalizer(a, func(b *block) { done <- b })
	}
	func run() int {
		setup()
		runtime.GC()
		a := <-done
		if a[8] != "live" { panic("lost string in restored array") }
		view := a[:]
		view[0] = a[8]
		return cap(view) + len(a[0])
	}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		checkFinalizerCall(t, ixgotest.Func(t, prog, "run"), 1, 13)
	}
}
