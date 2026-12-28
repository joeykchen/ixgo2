package compiler

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/runtime"
)

func invokeGoParity(fn *engine.Func, budget int, args ...engine.Value) (engine.Value, error) {
	v, _, err := frames.Invoke(fn, budget, args...)
	return v, err
}

func TestFilteredFrameHooks(t *testing.T) {
	var f *engine.Func
	var depth int
	p, q := hostLeafPrograms(t, func(c engine.CallFrame) {
		depth = len(engine.State(f).Frames)
		c.SetInt(0, c.Int(2))
	})
	for _, prog := range []*engine.Program{p, q} {
		f = bindProgram(t, prog)("run")
		if _, err := f.Call(engine.Int(1)); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			names []string
			want  []string
			depth int
		}{
			{[]string{"run"}, []string{"+run", "-run"}, 1},
			{[]string{"read"}, []string{"+read", "-read"}, 3},
			{[]string{"forward", "empty"}, []string{"+empty", "-empty", "+forward", "-forward"}, 2},
			{[]string{"forward", "read"}, []string{"+forward", "+read", "-read", "-forward"}, 3},
			{[]string{"absent"}, nil, 1},
		} {
			var events []string
			record := func(prefix string) func(engine.DebugInfo) {
				return func(d engine.DebugInfo) { events = append(events, prefix+d.Function) }
			}
			engine.State(f).Instance.SetFuncHookFor(tc.names, record("+"), record("-"))
			for _, budget := range []int{engine.DefaultBudget, 1} {
				events = nil
				if v, err := invokeGoParity(f, budget, engine.Int(9)); err != nil || v.Int() != 9 {
					t.Fatal(v, err)
				}
				if !slices.Equal(events, tc.want) || budget == engine.DefaultBudget && depth != tc.depth {
					t.Fatalf("%v budget=%d: events=%v, depth=%d", tc.names, budget, events, depth)
				}
			}
		}
	}
}

func TestFilteredLeafUnwind(t *testing.T) {
	for _, p := range statePrograms(t, `func add(a,b int)int{return a+b}
	func fail(){panic("stop")}
	func run()(v int){defer func(){recover()}();v=add(1,2);fail();return}`) {
		f := bindProgram(t, p)("run")
		var leaves []string
		engine.State(f).Instance.SetFuncHookFor([]string{"add", "fail"}, nil, func(d engine.DebugInfo) { leaves = append(leaves, d.Function) })
		if v, err := f.Call(); err != nil || v.Int() != 3 || !slices.Equal(leaves, []string{"add", "fail"}) {
			t.Fatal(v, err, leaves)
		}
	}
}

func TestFilteredNestedFrameOrder(t *testing.T) {
	const src = `func report(x int) int { if x==0{return 1}; return bridge(x-1)+1 }
	func bridge(x int) int { return report(x) }
	func run() int { return bridge(3)+bridge(1) }`
	for _, p := range statePrograms(t, src) {
		for _, budget := range []int{1, 7, engine.DefaultBudget} {
			f := bindProgram(t, p)("run")
			trace := func(names []string) []string {
				var events []string
				record := func(prefix string) func(engine.DebugInfo) {
					return func(d engine.DebugInfo) {
						if d.Function == "report" {
							events = append(events, prefix+d.Function)
						}
					}
				}
				engine.State(f).Instance.SetFuncHookFor(names, record("+"), record("-"))
				if v, err := invokeGoParity(f, budget); err != nil || v.Int() != 6 {
					t.Fatal(v, err)
				}
				return events
			}
			all := trace(nil)
			selected := trace([]string{"report"})
			if len(all) != 12 || !slices.Equal(all, selected) {
				t.Fatalf("budget=%d: all %v, filtered %v", budget, all, selected)
			}
		}
	}
}

func TestBoundMethodFrameReuse(t *testing.T) {
	opt := Options{ExposeMethods: true}
	p, err := opt.CompileFiles(map[string]string{"reuse.go": `package main
 type T int
 func(t T) Add(n int)int{return int(t)+n}`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	v, err := i.Named("T", engine.Int(40))
	if err != nil {
		t.Fatal(err)
	}
	method, err := i.BindMethod(v.Interface(), "Add")
	if err != nil {
		t.Fatal(err)
	}
	f := method.Func()
	// The method wrapper calls the body on a second frame. Inspect it
	// while suspended, then ensure returning releases all argument references.
	call := func(n int) *engine.Frame {
		t.Helper()
		f.Budget = 1
		result, err := f.Call(engine.Int(n))
		var child *engine.Frame
		for steps := 0; err == engine.ErrBudget && steps < 100; steps++ {
			if len(engine.State(f).Frames) > 1 {
				child = &engine.State(f).Frames[1]
			}
			result, err = f.Resume()
		}
		if err != nil || result.Int() != 40+n || child == nil {
			t.Fatalf("Add(%d): value=%v error=%v child=%p", n, result, err, child)
		}
		if len(engine.State(f).Frames) != 0 || engine.State(f).Caller != nil {
			t.Fatal("caller retained active frame")
		}
		for _, r := range engine.State(f).Regs {
			if r.X != nil || r.Text() != "" {
				t.Fatal("stale argument in cached registers")
			}
		}
		return child
	}
	if call(2) != call(3) {
		t.Fatal("child frame was not reused")
	}
}

func TestSelectPeerReadiness(t *testing.T) {
	p, err := Compile("main.go", `package main
	var send=make(chan int)
	var recv=make(chan int)
	var buffered=make(chan int,1)
	func run(){
		buffered<-7
		go func(){send<-42}()
		go func(){<-recv}()
		select{}
	}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{1, 7, 1000} {
		f := bindProgram(t, p)("run")
		if _, steps, err := frames.Invoke(f, budget); err != engine.ErrWouldBlock || steps > 201 {
			t.Fatal(steps, err)
		}

		// Inspect readiness before the random draw so this test is independent
		// of which ready case Go chooses first.
		channel := func(name string) engine.Slot { v, _ := engine.State(f).Instance.Global(name); return engine.SlotOf(v) }
		r := []engine.Slot{channel("send"), channel("recv"), channel("buffered"), {I: 5}, {}, {}, {}, {}}
		s := engine.Selection{Arms: []engine.SelectArm{
			{Instruction: engine.Instruction{Op: engine.OpChanRecvOK, D: 4, A: 0, B: engine.Reg(engine.Integer)}, PC: 1},
			{Instruction: engine.Instruction{Op: engine.OpChanSend, D: 3, A: 1, B: engine.Reg(engine.Integer)}, PC: 2},
			{Instruction: engine.Instruction{Op: engine.OpChanRecvOK, D: 6, A: 2, B: engine.Reg(engine.Integer)}, PC: 3},
		}}
		cases := s.SelectCases(f, r)
		if cases[0].Chan != engine.PeerReady || cases[1].Chan != engine.PeerReady || cases[2].Chan != reflect.ValueOf(r[2].X) {
			t.Fatal("select omitted a ready peer or native channel")
		}
		engine.SelectBufOf(engine.State(f).Instance).Put(cases)
		for range 3 {
			if s.Choose(f, r) == 0 {
				t.Fatal("lost ready case")
			}
		}
		if r[4].I != 42 || !r[5].Bool() || r[6].I != 7 || !r[7].Bool() || s.Choose(f, r) != 0 {
			t.Fatal("communication was lost or committed twice")
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectBuffer(t *testing.T) {
	p, err := Compile("main.go", `package main
	func send(q chan int) { select { case q <- 1: case q <- 2: } }
	func run(input chan int, tasks int) int {
		var off chan int
		full := make(chan int, 1)
		full <- 0
		done := make(chan int)
		for i := 2; i < tasks; i++ { go send(full) }
		go func() { select { case <-off: case n := <-input: done <- n } }()
		return <-done
	}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := bindProgram(t, p)("run")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tasks := range []int{3, engine.MaxCachedChannelArms / 2} {
		input := make(chan int, 1)
		if _, err := f.Call(engine.Chan(input), engine.Int(tasks)); err != engine.ErrWouldBlock {
			t.Fatal(err)
		}
		wait := func(ctx context.Context) *reflect.SelectCase {
			t.Helper()
			if err := engine.Wait(f, ctx); err != ctx.Err() {
				t.Fatal(err)
			}
			buf := *engine.SelectBufOf(engine.State(f).Instance)
			cases := buf[:cap(buf)]
			// Two control cases, one root receive and two arms per child.
			if len(cases) < 2*tasks+1 {
				t.Fatalf("lost select buffer for %d tasks", tasks)
			}
			for _, c := range cases {
				if c != (reflect.SelectCase{}) {
					t.Fatal("select buffer retained a case")
				}
			}
			return &cases[0]
		}
		previous := wait(ctx)
		// Make only the second arm of the last worker ready after all tasks park.
		input <- tasks
		if wait(context.Background()) != previous {
			t.Fatal("wait did not reuse the select buffer")
		}
		if v, err := f.Resume(); err != nil || v.Int() != tasks {
			t.Fatal(v, err)
		}
	}
}

// The pointer argument and the following value can refer to sibling
// fields. A suspension between them must not turn the read into a snapshot.
func TestSiblingFieldRead(t *testing.T) {
	const src = `
 type Row struct{ X, Y int }
 var row = Row{1,2}
 var nested = struct{ R Row }{Row{3,4}}
 func pair(x *int, y int) int { return *x*10+y }
 func read(p *Row) int { return func() int { return pair(&p.X, p.Y) }() }
 func direct() int { return read(&row) }
 func inner() int { return read(&nested.R) }
 func change() { row = Row{7,8} }
 `
	for _, p := range statePrograms(t, src) {
		bind := bindProgram(t, p)
		for name, want := range map[string]int{"direct": 12, "inner": 34} {
			if v, err := bind(name).Call(); err != nil || v.Int() != want {
				t.Fatal(name, v, err)
			}
		}
		f := bind("direct")
		f.Budget = 1
		changed := false
		v, err := f.Call()
		for err == engine.ErrBudget {
			top := currentFrame(f)
			if top.PC > 0 && top.Fn.Code[top.PC-1].Op == engine.OpFieldAddr {
				addr, read := top.Fn.Code[top.PC-1], top.Fn.Code[top.PC]
				if read.Op != engine.OpReadRef || read.A != addr.A || addr.D == addr.A {
					t.Fatalf("expected adjacent sibling access, got %v, %v", addr, read)
				}
				if _, err := bind("change").Call(); err != nil {
					t.Fatal(err)
				}
				changed = true
			}
			v, err = f.Resume()
		}
		if !changed || err != nil || v.Int() != 78 {
			t.Fatal(changed, v, err)
		}
	}
}

func TestCapturedPointerReads(t *testing.T) {
	const src = `type counter struct { n int }
	func (p *counter) read() int {
		return func() int {
			first := p.n
			p.n++
			return first*10 + p.n
		}()
	}
	func run() int {
		x := counter{3}
		return x.read()*100 + x.read()
	}`
	for _, p := range statePrograms(t, src) {
		checkReferenceResult(t, p, 3445)
		reads := 0
		for _, fn := range engine.CodeOf(p).Funcs {
			for _, op := range fn.Code {
				if op.Op == engine.OpReadCell && len(fn.Captures) > 0 {
					reads++
				}
			}
		}
		if reads != 1 {
			t.Fatalf("want one captured pointer load, got %d", reads)
		}
	}
}

func TestCapturedPointerReassignment(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   int
	}{
		{"p=q", 37},
		{"addr:=&(p); *addr=q", 37},
		{"func(){p=q}()", 37},
		{"for _,p=range []*counter{q}{}", 37},
		{"p,other:=q,1; _,_=p,other", 33}, // shadows the parameter
	} {
		src := `type counter struct{ n int }
		func calc(p,q *counter) int {
			change:=func(){` + tc.change + `}
			return func() int { a:=p.n; change(); return a*10+p.n }()
		}
		func run() int {return calc(&counter{3},&counter{7})}`
		for _, p := range statePrograms(t, src) {
			checkReferenceResult(t, p, tc.want)
		}
	}
}

const skippedCaptureRead = `package main
type item struct { N int }
func nested(p *item,execute bool) int {
 return func() int {
  if execute {
   return p.N
  }
  return 7
 }()
}
func run()int{ return nested(nil,false) }`

func TestPreloadDoesNotReportUntakenBranch(t *testing.T) {
	var lines, debug []int
	tt := runtime.NewExecutionTracker(func(p runtime.ExecutionPosition) {
		if !p.Clear {
			lines = append(lines, p.Position.Line)
		}
	})
	p, e := (Options{ExecutionTracker: tt}).CompileFiles(map[string]string{"x.go": skippedCaptureRead}, nil)
	if e != nil {
		t.Fatal(e)
	}
	fn := bindProgram(t, p)("run")

	engine.State(fn).Instance.SetDebug(func(d engine.DebugInfo) { debug = append(debug, d.Position.Line) })
	v, e := fn.Call()
	if e != nil || v.Int() != 7 {
		t.Fatal(v, e)
	}
	if slices.Contains(lines, 6) || slices.Contains(debug, 6) {
		t.Errorf("untaken line 6 attributed tracker %v debug %v", lines, debug)
	}
}

// Only the pointer value is stable. A write through the pointer still
// changes the record. Reassigning the parameter must freeze the old owner.
func TestPointerParameterSnapshot(t *testing.T) {
	const src = `
	type row struct{ X,Y int }
	func add(x *int, y int) { *x += y }
	func update(p *row) { add(&p.X,p.Y) }
	func (p *row) swap(q *row) {
	    p, p.Y = q, p.X
	    p.X++
	}
	func run() int {
	    a,b:=row{1,2},row{4,5}
	    update(&a)
	    a.swap(&b)
	    return a.X*1000+a.Y*100+b.X*10+b.Y
	}`
	for _, p := range statePrograms(t, src) {
		checkReferenceResult(t, p, 3355)
		fn := compiledFunc(p, "update")
		if in := fn.Code[0]; in.Op != engine.OpFieldAddr || in.A != 0 {
			t.Fatalf("unexpected pointer snapshot: %v", fn.Code)
		}
	}
}

func TestImmediateClosureFrames(t *testing.T) {
	const src = `
	func run() int {
		sum:=0
		for i:=0;i<4;i++{
			v:=i
			add:=func(x int){sum+=x+v}
			add(i)
		}
		return sum
	}
	func recurse(n int) int {
		if n==0{return 0}
		return func()int{return n+recurse(n-1)}()
	}
	func shared() int { x:=0; add:=func(){x++};add();add();return x }
	func save() func(){ x:=0; add:=func(){x++};add();return add }
	func later() { x:=0; defer func(){x++}() }
	func spawn() { x:=0; go func(){x++}() }
	`
	for _, p := range statePrograms(t, src) {
		for _, name := range []string{"run", "recurse", "shared", "save", "later", "spawn"} {
			fn := compiledFunc(p, name)
			planned := slices.ContainsFunc(fn.ExecutionCode(), func(in engine.Instruction) bool { return in.Op == engine.OpClosureCall })
			if planned != (name == "run" || name == "recurse" || name == "later") {
				t.Errorf("%s closure call planned=%v", name, planned)
			}
		}
		f := bindProgram(t, p)("run")
		i := engine.State(f).Instance
		for _, budget := range []int{1, 2, 3, 7, engine.DefaultBudget} {
			v, steps, err := frames.Invoke(f, budget)
			if err != nil || v.Int() != 12 {
				t.Fatal(v, err)
			}
			var calls int
			i.SetFuncHook(func(d engine.DebugInfo) {
				if d.Function == "run$1" {
					calls++
				}
			}, nil)
			v, observed, err := frames.Invoke(f, budget)
			i.SetFuncHook(nil, nil)
			if err != nil || v.Int() != 12 || steps != observed || calls != 4 {
				t.Fatalf("budget %d: %v %v, %d calls, steps %d/%d", budget, v, err, calls, steps, observed)
			}
		}
		g := bindProgram(t, p)("recurse")
		for _, budget := range []int{1, engine.DefaultBudget, engine.DefaultBudget} {
			if v, err := invokeGoParity(g, budget, engine.Int(5)); err != nil || v.Int() != 15 {
				t.Fatal(v, err)
			}
		}
	}
}
