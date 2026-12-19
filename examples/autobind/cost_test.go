package main

import (
	"testing"

	"github.com/joeykchen/ixgo2/examples/autobind/ledger"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Both entry points run the same loop against the generated Ledger bindings.
// The helper lets the VM exercise its host forwarding optimization.
const costSource = `package main

import "github.com/joeykchen/ixgo2/examples/autobind/ledger"

func Direct() int {
	s := 0
	for i := 0; i < 64; i++ {
		s += ledger.Cost(i, 1)
	}
	return s
}

func ViaHelper() int {
	s := 0
	for i := 0; i < 64; i++ {
		s += helper(i, 1)
	}
	return s
}

func helper(a, b int) int { return ledger.Cost(a, b) }
`

var costModes = []string{"Go", "Generated", "GeneratedPure"}

func costRunner(t testing.TB, mode, entry string) func() {
	t.Helper()
	const key = ledgerPath + ".Cost"
	b := Bindings()
	spec := b[key].(ixgo2.HostSpec)
	if spec.Effect != ixgo2.EffectPure {
		t.Fatal("generated Cost binding lost its effect")
	}
	switch mode {
	case "Go":
		b[key] = ledger.Cost
	case "Generated":
		spec.Effect = ixgo2.EffectUnknown
		b[key] = spec
	case "GeneratedPure":
	default:
		t.Fatalf("unknown binding %q", mode)
	}
	h := xgo.Host{Frontend: xgofront.Config{API: api}, Bindings: b}
	p, err := h.Compile(map[string][]byte{"main.xgo": []byte(costSource)})
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	fn, err := i.Bind(entry)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		v, err := fn.Call()
		if err != nil || v.Int() != 2016 {
			t.Fatalf("%s returned %v, %v, want int(2016)", entry, v, err)
		}
	}
}

func TestCostBindings(t *testing.T) {
	for _, mode := range costModes {
		for _, entry := range []string{"Direct", "ViaHelper"} {
			t.Run(mode+"/"+entry, func(t *testing.T) {
				costRunner(t, mode, entry)()
			})
		}
	}
}

func BenchmarkCostBindings(b *testing.B) {
	for _, mode := range costModes {
		for _, entry := range []string{"Direct", "ViaHelper"} {
			b.Run(mode+"/"+entry, func(b *testing.B) {
				run := costRunner(b, mode, entry)
				run()
				b.ReportAllocs()
				for b.Loop() {
					run()
				}
			})
		}
	}
}
