package upstream

import (
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayTrackingHosts(t *testing.T) {
	report := scanCorpus(t)
	for _, name := range []string{"TestExecutionTrackerRestoresAcrossHostCallback", "TestExecutionTrackerFiltersBeforeSavingPosition", "TestExecutionStackHostCallbacks", "TestExecutionTrackerRestoresAcrossInterpreters"} {
		t.Run(name, func(t *testing.T) {
			srcs := scriptsFor(report, "execution_test.go", name, "main")
			if len(srcs) == 0 {
				t.Fatal("missing source")
			}
			var source, inner string
			for _, src := range srcs {
				if strings.Contains(src, "inner.go") {
					inner = src
				} else {
					source = src
				}
			}
			filter := func(p token.Position) bool {
				switch name {
				case "TestExecutionTrackerFiltersBeforeSavingPosition":
					return p.Filename == "user.go"
				case "TestExecutionStackHostCallbacks":
					return strings.HasSuffix(p.Filename, ".spx")
				}
				return true
			}
			stacks := name == "TestExecutionStackHostCallbacks"
			compare := func(reference bool, budget int) []string {
				var events []string
				var stack []token.Position
				var checked, called bool
				var id uint64
				observe := func(g uint64, pos token.Position, clear bool, frames []token.Position) {
					if id == 0 {
						id = g
					}
					if g == 0 || g != id {
						t.Fatalf("changed id %d to %d", id, g)
					}
					if clear {
						events = append(events, "clear")
						return
					}
					pos.Column = 0
					events = append(events, pos.String())
					if stacks {
						stack = frames
					}
				}
				hooks := x.Bindings{}
				callback := func(cb func()) {
					if len(events) == 0 {
						t.Fatal("missing caller")
					}
					before := events[len(events)-1]
					cb()
					if events[len(events)-1] != before {
						t.Fatalf("lost callback caller: %v", events)
					}
					called = true
				}
				switch name {
				case "TestExecutionTrackerRestoresAcrossHostCallback":
					hooks["Invoke"] = callback
				case "TestExecutionTrackerFiltersBeforeSavingPosition":
					hooks["Check"] = func() {
						checked = true
						if len(events) == 0 || events[len(events)-1] != "user.go:10" {
							t.Fatal(events)
						}
					}
				case "TestExecutionStackHostCallbacks":
					hooks["Host"] = callback
					hooks["Check"] = func() {
						checked = true
						if len(stack) != 3 || stack[0].Filename != "Stage.spx" || stack[0].Line != 20 || stack[1].Line != 11 || stack[2].Line != 11 {
							t.Fatal(stack)
						}
					}
				}
				if reference {
					tr := ixgo.NewExecutionTracker(func(e ixgo.ExecutionPosition) { observe(e.GoroutineID, e.Position, e.Clear, e.Stack) }, ixgo.ExecutionOptions{TrackStack: stacks, Filter: filter})
					defer tr.Close()
					ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
					ctx.SetExecutionTracker(tr)
					if inner != "" {
						innerCtx := ixgo.NewContext(ixgo.SupportMultipleInterp)
						innerCtx.SetExecutionTracker(tr)
						nested := loadContext(t, innerCtx, inner)
						hooks["CallInner"] = func() {
							checked = true
							if v, err := nested.RunFunc("Root", 41); err != nil || v != 42 {
								t.Fatal(v, err)
							}
						}
					}
					for k, v := range hooks {
						ctx.RegisterExternal("main."+k, v)
					}
					i, err := ctx.LoadInterp("execution.go", source)
					if err != nil {
						t.Fatal(err)
					}
					defer i.UnsafeRelease()
					if _, err := i.RunFunc("Root"); err != nil {
						t.Fatal(err)
					}
				} else {
					tr := x.NewExecutionTracker(func(e x.ExecutionPosition) { observe(e.GoroutineID, e.Position, e.Clear, e.Stack) }, x.ExecutionOptions{TrackStack: stacks, Filter: filter})
					defer tr.Close()
					if inner != "" {
						nested := trackedFunction(t, inner, "Root", nil, tr)
						hooks["CallInner"] = func() {
							checked = true
							if v, err := invoke(nested, budget, x.Int(41)); err != nil || v.Int() != 42 {
								t.Fatal(v, err)
							}
						}
					}
					f := trackedFunction(t, source, "Root", hooks, tr)
					if _, err := invoke(f, budget); err != nil {
						t.Fatal(err)
					}
				}
				if _, ok := hooks["Check"]; ok && !checked {
					t.Fatal("missing Check")
				}
				if (stacks || hooks["Invoke"] != nil) && !called {
					t.Fatal("missing callback")
				}
				if inner != "" && !checked || len(events) == 0 || events[len(events)-1] != "clear" {
					t.Fatalf("missing callback or clear %v", events)
				}
				return events
			}
			want := compare(true, limit)
			for _, budget := range []int{limit, 1} {
				if got := compare(false, budget); !slices.Equal(got, want) {
					t.Fatalf("budget=%d got=%v want=%v", budget, got, want)
				}
			}
		})
	}
}
