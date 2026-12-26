package runtime_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDebugBudget(t *testing.T) {
	for _, src := range []string{
		"func run(n int)int {for n<10 { n++ };return n}",
		"func run(n int)int {for k,v:=range map[int]int{1:10}{if k>0 {n+=v}};return n}",
		"func run(n int)int {for _,v:=range map[int][]int{1:{10}}{n+=v[0]};return n}",
		"func run(n int)int { c:=make(chan int);go func(){c<-n+10}();return <-c }",
		"func run(n int)int {defer func(){n++}();n+=10;return n}",
	} {
		p := ixgotest.Compile(t, src, nil)
		count := func(budget int, hook bool) ([]x.DebugInfo, int) {
			i := ixgotest.New(t, p)
			var trace []x.DebugInfo
			if hook {
				i.SetDebug(func(d x.DebugInfo) {
					if !d.Position.IsValid() || d.PC == 0 || d.Function == "" {
						t.Fatalf("invalid event %+v", d)
					}
					trace = append(trace, d)
				})
			}
			f := ixgotest.Bind(t, i, "run")
			f.Budget = budget
			v, e := f.Call(x.Int(0))
			n := 1
			for errors.Is(e, x.ErrBudget) && n < 1000 {
				v, e = f.Resume()
				n++
			}
			if e != nil || v.Int() != 10 {
				t.Fatal(src, v, e)
			}
			return trace, n
		}
		full, _ := count(1000, true)
		steps, n := count(1, true)
		_, plain := count(1, false)
		if len(full) == 0 || !reflect.DeepEqual(full, steps) || n != plain {
			t.Fatalf("%s: full=%v, single=%v, resumes=%d vs %d", src, full, steps, n, plain)
		}
	}
}

func TestObserveRecovery(t *testing.T) {
	p := ixgotest.Compile(t, `
        func broken(x any) int { return x.(int) }
        func run()(v any){ defer func(){ v = recover() }(); return broken("bad") }
    `, nil)
	i := ixgotest.New(t, p)
	other := ixgotest.New(t, p)
	var events []x.PanicInfo
	i.SetPanic(func(info *x.PanicInfo) {
		events = append(events, *info)
		info.Value = "replacement"
	})
	got := ixgotest.Invoke(t, i, "run")
	if got.Interface() != "replacement" || len(events) != 1 || events[0].Function != "broken" || events[0].Unhandled || events[0].CommaOK {
		t.Fatal(got, events)
	}
	for _, vm := range []*x.Instance{other, i} {
		if vm == i {
			i.SetPanic(nil)
		}
		if v := ixgotest.Invoke(t, vm, "run"); v.Interface() == "replacement" || len(events) != 1 {
			t.Fatal(v, events)
		}
	}
}

func TestObserverFailure(t *testing.T) {
	p := ixgotest.Compile(t, `func run(n int)int { if n==0 { panic("script") }; return n }`, nil)
	for _, debug := range []bool{true, false} {
		i := ixgotest.New(t, p)
		if debug {
			i.SetDebug(func(x.DebugInfo) { panic("hook") })
		} else {
			i.SetPanic(func(*x.PanicInfo) { panic("hook") })
		}
		f := ixgotest.Bind(t, i, "run")
		func() {
			defer func() {
				if v := recover(); v != "hook" {
					t.Fatalf("host panic=%v", v)
				}
			}()
			f.Call(x.Int(0))
		}()
		i.SetDebug(nil)
		i.SetPanic(nil)
		if v := ixgotest.Call(t, f, x.Int(7)); v.Int() != 7 {
			t.Fatal(v)
		}
	}
}

func callPanic(t *testing.T, f *x.Func, args ...x.Value) *x.PanicError {
	t.Helper()
	_, err := f.Call(args...)
	fault, ok := errors.AsType[*x.PanicError](err)
	if !ok {
		t.Fatalf("expected script panic, got %v", err)
	}
	return fault
}

func TestPanicPayloadIdentity(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, "func run(v any) { panic(v) }", nil))
	f := ixgotest.Bind(t, i, "run")
	payload := []int{1}
	for _, replace := range []bool{false, true} {
		var escaped, raised int
		i.SetPanic(func(info *x.PanicInfo) {
			if info.Unhandled {
				escaped++
				return
			}
			raised++
			if replace {
				info.Value = []int{1}
			}
		})
		pe := callPanic(t, f, x.Any(payload))
		if raised != 1 || escaped > 1 || (escaped == 1) != replace {
			t.Fatalf("replace=%v: raised=%d escaped=%d error=%v", replace, raised, escaped, pe)
		}
		if (&pe.Value.([]int)[0] != &payload[0]) != replace {
			t.Fatal("slice identity changed")
		}
	}
}

func TestUnhandledPanicSite(t *testing.T) {
	p := ixgotest.Compile(t, `func divide(n int){ _ = 12 / n }
func outer(){ divide(0) }
func boom(){ panic("raised") }
func caught(){ defer func(){_=recover()}(); boom() }
func replace(){ defer func(){panic("replacement")}(); boom() }
func comma(){var v any; _,_=v.(int)}
`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		var events []x.PanicInfo
		var escaped []x.PanicError
		i.SetPanic(func(info *x.PanicInfo) { events = append(events, *info) })
		i.SetUnhandledPanic(func(e x.PanicError) { escaped = append(escaped, e) })
		// Both the failed assertion and the recovered panic are visible to
		// the instruction observer. Neither escapes the invocation.
		ixgotest.Invoke(t, i, "comma")
		ixgotest.Invoke(t, i, "caught")
		if len(events) != 2 || !events[0].CommaOK || len(escaped) != 0 {
			t.Fatal(events, escaped)
		}
		for _, tc := range []struct {
			name, origin string
			line, events int
		}{
			{"outer", "divide", 2, 1},
			{"boom", "boom", 4, 1},
			{"replace", "replace$1", 6, 2},
		} {
			events, escaped = nil, nil
			f := ixgotest.Bind(t, i, tc.name)
			f.Budget = 1
			_, err := f.Call()
			for err == x.ErrBudget {
				_, err = f.Resume()
			}
			var fault *x.PanicError
			if !errors.As(err, &fault) || len(escaped) != 1 || len(events) != tc.events {
				t.Fatal(tc.name, err, events, escaped)
			}
			got := escaped[0]
			if got.Function != tc.origin || got.Position.Filename != "script.go" || got.Position.Line != tc.line || got.Message() != fault.Message() || got.Position != fault.Position {
				t.Fatal(tc.name, got, fault)
			}
			last := events[len(events)-1]
			if tc.name == "outer" {
				frames := slices.Collect(got.Frames())
				if len(frames) != 2 || frames[0].Position != got.Position || frames[1].Function != "outer" || frames[1].Position.Line != 3 {
					t.Fatal(frames)
				}
				if !last.Unhandled || last.Function != "outer" || last.Position != last.Declaration || last.Position.Line != 3 {
					t.Fatal("task exit", last)
				}
			} else if last.Position != got.Position || last.Function != got.Function || last.Unhandled {
				t.Fatal(tc.name, last)
			}
		}
		i.SetUnhandledPanic(nil)
		fault := callPanic(t, ixgotest.Bind(t, i, "outer"))
		if len(slices.Collect(fault.Frames())) != 0 {
			t.Fatal("unobserved fault acquired a stack", fault)
		}
	}
}

func TestUnhandledCallbackPanic(t *testing.T) {
	var next x.HostCallback
	p := ixgotest.Compile(t, `func save(func())
func install(){ save(func(){panic("event")}) }
`, x.Bindings{"save": x.HostFunc[func(func())](func(f x.CallFrame) { next = f.Callback(0) })})
	i := ixgotest.New(t, p)
	ixgotest.Invoke(t, i, "install")
	var got []x.PanicError
	i.SetUnhandledPanic(func(e x.PanicError) { got = append(got, e) })
	for range 2 {
		if v := callbackPanic(func() { next() }); v != "event" {
			t.Fatal("lost callback payload", v)
		}
		i.SetUnhandledPanic(nil)
	}
	if len(got) != 1 || got[0].Position.Line != 3 || got[0].Message() != "event" {
		t.Fatal(got)
	}
}

func TestSyntheticInitPanicFrames(t *testing.T) {
	p := ixgotest.Compile(t, `func install(){ register(func(){}) }
func init(){ install() }
`, x.Bindings{"register": x.HostFunc[func(func())](func(x.CallFrame) { panic("registration failed") })})
	// New runs package initializers before the caller can install a hook.
	_, err := p.New()
	var fault *x.PanicError
	if !errors.As(err, &fault) || fault.Value != "registration failed" {
		t.Fatal(err)
	}
	frames := slices.Collect(fault.Frames())
	if len(frames) != 3 || frames[0].Position.IsValid() ||
		frames[1].Function != "install" || frames[1].Position.Line != 2 ||
		frames[2].Function != "init" || frames[2].Position.Filename != "script.go" || frames[2].Position.Line != 3 {
		t.Fatalf("missing callers of synthetic host frame: %+v", frames)
	}
}

func TestUnhandledPanicSnapshotReuse(t *testing.T) {
	p := ixgotest.Compile(t, `func boom(){ panic("original") }
func replace(){ panic("replacement") }
func run(n int){
	if n == 1 { defer replace() }
	if n == 2 { defer func(){ recover() }() }
	boom()
}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		f := ixgotest.Bind(t, i, "run")
		var saved x.PanicError
		i.SetUnhandledPanic(func(e x.PanicError) { saved = e })
		first := callPanic(t, f, x.Int(1))
		// Recover another panic using the same handle, then disable
		// collection. Neither call may mutate the earlier snapshots.
		ixgotest.Call(t, f, x.Int(2))
		i.SetUnhandledPanic(nil)
		last := callPanic(t, f, x.Int(0))
		if last.Value != "original" || last.Previous != nil || len(slices.Collect(last.Frames())) != 0 {
			t.Fatal(last)
		}
		for _, fault := range []*x.PanicError{first, &saved} {
			if fault.Value != "replacement" || fault.Function != "replace" || fault.Previous == nil || fault.Previous.Value != "original" || fault.Previous.Function != "boom" {
				t.Fatalf("lost panic chain: %+v", fault)
			}
			for _, part := range []*x.PanicError{fault, fault.Previous} {
				frames := slices.Collect(part.Frames())
				if len(frames) != 2 || frames[0].Function != part.Function || frames[0].Position != part.Position || frames[1].Function != "run" {
					t.Fatalf("lost frames of %v: %+v", part, frames)
				}
			}
		}
	}
}

func TestNestedPanicChain(t *testing.T) {
	p := ixgotest.Compile(t, `
		func inner() { panic("inner") }
		func middle() { defer inner(); panic("middle") }
		func outer() { defer middle(); panic("outer") }
	`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		i.SetUnhandledPanic(func(x.PanicError) {})
		fault := callPanic(t, ixgotest.Bind(t, i, "outer"))
		for _, name := range []string{"inner", "middle", "outer"} {
			if fault == nil || fault.Value != name || fault.Function != name {
				t.Fatalf("want panic from %s, got %+v", name, fault)
			}
			if frames := slices.Collect(fault.Frames()); len(frames) == 0 || frames[0].Function != name {
				t.Fatalf("lost frames of %s: %+v", name, frames)
			}
			fault = fault.Previous
		}
		if fault != nil {
			t.Fatalf("unexpected panic %v", fault)
		}
	}
}

func panicFrameEvents(i *x.Instance, names []string, call func()) (any, []string) {
	var events []string
	hook := func(prefix string) func(x.DebugInfo) {
		return func(d x.DebugInfo) { events = append(events, prefix+d.Function) }
	}
	i.SetFuncHookFor(names, hook("+"), hook("-"))
	v := callbackPanic(call)
	return v, events
}

func TestHostPanicFrameHooks(t *testing.T) {
	h := x.Bindings{"boom": func() { panic("host") }}
	p := ixgotest.Compile(t, "func run(){child()}; func child(){boom()}", h)
	for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, program)
		f := ixgotest.Bind(t, i, "run")
		f.PropagateHostPanics = true
		for _, tc := range []struct{ filter, want []string }{
			{nil, []string{"+run", "+child", "-child", "-run"}},
			{[]string{"run"}, []string{"+run", "-run"}},
			{[]string{"child"}, []string{"+child", "-child"}},
		} {
			v, got := panicFrameEvents(i, tc.filter, func() { f.Call() })
			if v != "host" || !slices.Equal(got, tc.want) {
				t.Fatalf("panic %v, hooks %v, want %v", v, got, tc.want)
			}
		}
	}
}

func TestNativeCallbackHooks(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
func run(f func(int) int) int {
    pc := reflect.ValueOf(f).Pointer()
    if pc == 0 || pc == reflect.ValueOf(run).Pointer() { return -1 }
    return f(21)
}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		cb, err := i.BindCallback(func(n int) int { return n * 2 })
		if err != nil {
			t.Fatal(err)
		}
		var entry uintptr
		for _, name := range []string{"run", "callback"} {
			var got []string
			i.SetFuncHookFor([]string{name}, func(d x.DebugInfo) {
				got = append(got, d.Function)
				if d.PC == 0 || d.PC == entry {
					t.Errorf("unexpected PC %d for %s", d.PC, d.Function)
				}
				entry = d.PC
			}, nil)
			if v := ixgotest.Invoke(t, i, "run", cb); v.Int() != 42 || !slices.Equal(got, []string{name}) {
				t.Errorf("filter %q: got %v, events %v", name, v, got)
			}
		}
	}
}

func TestUnhandledObserverFrameExit(t *testing.T) {
	p := ixgotest.Compile(t, "func run(n int)int{return divide(n)}; func divide(n int)int{return 42/n}", nil)
	for _, budget := range []int{1, 1000} {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "run")
		f.Budget = budget
		i.SetUnhandledPanic(func(x.PanicError) { panic("hook") })
		resumed := false
		v, got := panicFrameEvents(i, nil, func() {
			if _, err := f.Call(x.Int(0)); err == x.ErrBudget {
				resumed = true
				f.Budget = x.DefaultBudget
				f.Resume()
			}
		})
		if resumed != (budget == 1) {
			t.Fatalf("budget %d resumed=%v", budget, resumed)
		}
		if v != "hook" || !slices.Equal(got, []string{"+run", "+divide", "-divide", "-run"}) {
			t.Fatalf("budget %d panic %v, hooks %v", budget, v, got)
		}
	}
}
