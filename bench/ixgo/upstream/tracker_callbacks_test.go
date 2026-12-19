package upstream

import (
	"fmt"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayExecutionStackWaitsForOwnPosition(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "TestExecutionStackWaitsForOwnPosition").Source
	filter := func(p token.Position) bool { return strings.HasSuffix(p.Filename, ".spx") }
	run := func(ref bool, budget int) []string {
		var events []string
		var id, seq uint64
		var pos token.Position
		var stack []token.Position
		var cleared, checked, called bool
		observe := func(g, n uint64, p token.Position, clear bool, frames []token.Position) {
			if g == 0 || id != 0 && g != id || n <= seq {
				t.Errorf("id=%d sequence=%d after %d %d", g, n, id, seq)
			}
			id, seq, pos, cleared, stack = g, n, p, clear, frames
			events = append(events, fmt.Sprintf("%d %v %v %v", n, p, frames, clear))
		}
		host := func(empty, bridge func()) {
			called = true
			before, root := seq, pos
			if cleared || len(stack) != 1 || pos.Line != 10 {
				t.Errorf("root=%v", events)
			}
			empty()
			if seq != before {
				t.Errorf("empty callback changed position: %v", events)
			}
			bridge()
			if cleared || pos.Filename != root.Filename || pos.Line != root.Line || len(stack) != 1 {
				t.Errorf("bridge lost caller: %v", events)
			}
		}
		check := func() {
			checked = true
			if len(stack) != 2 || stack[0].Line != 20 || stack[1].Line != 10 {
				t.Errorf("unexpected stack: %v", stack)
			}
		}
		if ref {
			ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg)
			tr := ixgo.NewExecutionTracker(func(e ixgo.ExecutionPosition) {
				observe(e.GoroutineID, e.Sequence, e.Position, e.Clear, e.Stack)
			}, ixgo.ExecutionOptions{TrackStack: true, Filter: filter})
			defer tr.Close()
			ctx.SetExecutionTracker(tr)
			ctx.RegisterExternal("main.Host", host)
			ctx.RegisterExternal("main.Check", check)
			i, err := ctx.LoadInterp("execution.go", src)
			if err != nil {
				t.Fatal(err)
			}
			defer i.UnsafeRelease()
			if result, err := i.RunFunc("Root"); err != nil || result != nil {
				t.Fatal(result, err)
			}
		} else {
			tr := x.NewExecutionTracker(func(e x.ExecutionPosition) {
				observe(e.GoroutineID, e.Sequence, e.Position, e.Clear, e.Stack)
			}, x.ExecutionOptions{TrackStack: true, Filter: filter})
			defer tr.Close()
			f := trackedFunction(t, src, "Root", x.Bindings{"Host": host, "Check": check}, tr)
			if result, err := invoke(f, budget); err != nil || result.Interface() != nil {
				t.Fatal(result, err)
			}
		}
		if !called || !checked || !cleared || len(stack) != 0 {
			t.Fatalf("host=%v checked=%v, events=%v", called, checked, events)
		}
		return events
	}
	want := run(true, limit)
	t.Logf("ixgo events: %v", want)
	for _, budget := range []int{limit, 1} {
		if got := run(false, budget); !slices.Equal(got, want) {
			t.Fatalf("budget=%d ixgo=%v ixgo2=%v", budget, want, got)
		}
	}
}
