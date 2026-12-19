package upstream

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// ixgo's private SSA register numbers have no bytecode correspondence.
// Check observable storage, values and that a missing operand stays absent.
func TestReplayDescriptionRegisterLookup(t *testing.T) {
	src := symbolSource(t, "instruction_test.go", "TestDescriptionRegisterLookup")
	files := map[string]string{"lookup.go": src, "probe.go": `package main
func Probe() int { return Global+3 }
`}
	ref := receiverReference(t, "main", files)
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Probe")
	if err != nil {
		t.Fatal(err)
	}
	a, ok := ref.GetVarAddr("Global")
	if !ok {
		t.Fatal("missing reference Global")
	}
	b, ok := i.GlobalAddr("Global")
	if !ok {
		t.Fatal("missing Global")
	}
	if _, ok := i.GlobalAddr("missing"); ok {
		t.Fatal("unexpected address")
	}
	reg := -1
	for n, budget := range []int{limit, 1} {
		*a.(*int) = n
		*b.(*int) = n
		var saved x.DebugInfo
		i.SetDebug(func(d x.DebugInfo) {
			if d.Name() != "Global" {
				if d.Register() != -1 {
					t.Fatal("unexpected register", d)
				}
				return
			}
			_, value, ok := compiler.AsVar(&d)
			if !ok || value != n || d.Register() < 0 {
				t.Fatal(d, value, ok)
			}
			if reg < 0 {
				reg = d.Register()
			}
			if d.Register() != reg || f.Stack()[0].Register() != reg {
				t.Fatal("unstable source register")
			}
			saved = d
		})
		want, err := ref.RunFunc("Probe")
		if err != nil {
			t.Fatal(err)
		}
		got, err := invoke(f, budget)
		if err != nil || got.Interface() != want || want != n+3 || saved.Register() < 0 {
			t.Fatal(got, err, want, saved)
		}
		if allocs := testing.AllocsPerRun(100, func() {
			if saved.Register() != reg {
				t.Fatal("lost source register")
			}
		}); allocs != 0 {
			t.Fatal("register lookup allocated", allocs)
		}
		*b.(*int)++
		if _, value, ok := compiler.AsVar(&saved); !ok || value != n {
			t.Fatal("live debug operand")
		}
		if ptr, ok := i.GlobalAddr("main.Global"); !ok || ptr != b {
			t.Fatal("unstable global")
		}
	}
}
