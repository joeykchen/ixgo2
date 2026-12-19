package host_test

import (
	"slices"
	"sync"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestTypedHostWindow(t *testing.T) {
	var seen int
	hosts := x.Bindings{
		"bridge.Sum": func(a ...int) int {
			if a == nil {
				return -1
			}
			if len(a) == 0 {
				return 0
			}
			n := 0
			for _, v := range a {
				n += v
			}
			a[0]++
			seen = n
			return n
		},
		"bridge.Add":  func(a ...float64) float64 { return a[0] + a[1] },
		"bridge.All":  func(a ...bool) bool { return a[0] && a[1] },
		"bridge.Join": func(a ...string) string { return a[0] + a[1] },
		"bridge.Apply": func(f func(int) int) int {
			if f == nil {
				return -1
			}
			f(1)
			return f(2) + 1
		},
	}
	p := ixgotest.Compile(t, `import "bridge"
    func pair()(int,int){return 20,22}
    func run()bool{
        if bridge.Sum()!=-1 || bridge.Sum(nil...)!=-1 || bridge.Sum([]int{}...)!=0{return false}
        a:=[]int{2,3}
        sum:=bridge.Sum
        if bridge.Sum(a...)!=5 || a[0]!=3 || sum(a...)!=6 || a[0]!=4{return false}
        if sum(1,2,3)!=6 || bridge.Sum(pair())!=42 || bridge.Sum(7)!=7{return false}
        if bridge.Add(1.5,2.5)!=4 || !bridge.All(true,true) || bridge.Join("X","Go")!="XGo"{return false}
        n:=6
        defer bridge.Sum(n,15)
        n++
        return bridge.Apply(nil)==-1 && bridge.Apply(func(x int)int { n+=x;return n })==11 && n==10
    }`, hosts)
	q := ixgotest.Rebind(t, p, hosts)
	for _, program := range []*x.Program{p, q} {
		seen = 0
		ixgotest.CheckScheduled(t, program, true)
		if seen != 21 {
			t.Fatalf("defer saw %d", seen)
		}
	}
}

// Both scalar instances share one read-only argument window. The same
// call from a mixed frame must expose an identical host call site.
func TestLiteralHostWindow(t *testing.T) {
	var mu sync.Mutex
	var sites []x.HostCallSite
	report := x.HostFunc[func(string)](func(c x.CallFrame) {
		checkMessage(t, c.String(0))
		mu.Lock()
		sites = append(sites, c.Site())
		mu.Unlock()
	})
	checkLiteralWindow(t, report)
	for j, site := range sites {
		if site.ArgBase == 0 || site.ResCount != 0 || site != sites[0] {
			t.Fatalf("site %d: %v, first %v", j, site, sites[0])
		}
	}
	if len(sites) != 6 {
		t.Fatalf("got %d calls, want 6", len(sites))
	}
	checkLiteralWindow(t, func(s string) { checkMessage(t, s) })
}

func checkMessage(t *testing.T, got string) {
	if got != "negative" {
		t.Errorf("report(%q)", got)
	}
}

func checkLiteralWindow(t *testing.T, report any) {
	t.Helper()
	h := x.Bindings{"report": report}
	p := ixgotest.Compile(t, `
		func check(n int) { if n < 0 { report("negative") } }
		func mixed() string { check(-1); return "done" }
	`, h)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		if !slices.ContainsFunc(prog.ExplainPlan(), func(f x.FunctionPlan) bool {
			return f.Name == "check" && f.Frame == "word" && f.EntryGuard == "literal_host"
		}) {
			t.Fatalf("missing scalar entry guard: %+v", prog.ExplainPlan())
		}
		ixgotest.Call(t, ixgotest.Func(t, prog, "mixed"))
		var wg sync.WaitGroup
		for range 2 {
			f := ixgotest.Func(t, prog, "check")
			wg.Go(func() {
				if _, err := f.Call(x.Int(-1)); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
}
