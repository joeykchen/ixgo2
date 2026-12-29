package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func publishInvoice(t testing.TB, source string) (*ixgo2.Program, []byte) {
	t.Helper()
	p, err := compiler.Compile("invoice.go", source, Bindings())
	if err != nil {
		t.Fatal(err)
	}
	image, err := ixgo2.MarshalEntryPoints(p, "Attach", "Bill")
	if err != nil {
		t.Fatal(err)
	}
	return p, image
}

func TestObjectIsolation(t *testing.T) {
	p, image := publishInvoice(t, script)
	q, err := (ixgo2.LoadOptions{}).LoadBytecode(image, Bindings())
	if err != nil {
		t.Fatal(err)
	}
	// Attach all clients before the first call so a shared handle
	// would redirect every credit to the last ledger.
	var clients [4]customer
	var bills [4]*ixgo2.Func
	for n, program := range []*ixgo2.Program{p, p, q, q} {
		clients[n].book.Total = n
		bills[n], err = open(program, &clients[n])
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct{ client, hours int }{{0, 2}, {2, 1}, {1, 3}, {3, 2}, {0, 4}} {
		if _, err := bills[item.client].Call(ixgo2.Int(item.hours)); err != nil {
			t.Fatal(err)
		}
	}
	for n, want := range []int{42, 22, 9, 17} {
		if got := clients[n].book.Total; got != want {
			t.Errorf("client %d total = %d, want %d", n, got, want)
		}
	}
}

func TestFailedAttach(t *testing.T) {
	var saved func(int) int
	cleaned := 0
	p, err := compiler.Compile("invoice.go", `package main
func save(func(int) int)
func visit(func())
func init(){ save(func(n int) int { return n }) }
func Attach(any){ visit(func(){ select{} }) }
func Bill(int){}`, ixgo2.Bindings{
		"save":  func(cb func(int) int) { saved = cb },
		"visit": func(cb func()) { defer func() { cleaned++ }(); cb() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if bill, err := open(p, new(customer)); bill != nil || err != ixgo2.ErrWouldBlock {
		t.Fatal(bill, err)
	}
	if cleaned != 1 {
		t.Errorf("host cleanups = %d, want 1", cleaned)
	}
	if saved == nil || saved(42) != 0 {
		t.Fatal("expected a disabled callback after failed Attach")
	}
}

// BenchmarkInvoiceStartup measures the first bill for a new customer.
// Model a larger script library with quote functions this host never calls.
func BenchmarkInvoiceStartup(b *testing.B) {
	var src strings.Builder
	src.WriteString(script)
	for rate := 1; rate <= 128; rate++ {
		fmt.Fprintf(&src, "func Quote%d(hours int) int { return ledger.Cost(hours, %d) }\n", rate, rate)
	}
	p, selected := publishInvoice(b, src.String())
	full, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		b.Fatal(err)
	}

	bindings := Bindings()
	load := func(b *testing.B, image []byte) *ixgo2.Program {
		program, err := (ixgo2.LoadOptions{}).LoadBytecode(image, bindings)
		if err != nil {
			b.Fatal(err)
		}
		return program
	}
	bench := func(name string, image []byte, linked *ixgo2.Program) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				program := linked
				if program == nil {
					program = load(b, image)
				}
				client := new(customer)
				bill, err := open(program, client)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := bill.Call(ixgo2.Int(6)); err != nil || client.book.Total != 42 {
					b.Fatalf("first bill: total %d, error %v", client.book.Total, err)
				}
			}
			b.ReportMetric(float64(len(image)), "bytes/image")
		})
	}
	bench("Full", full, nil)
	bench("Selected", selected, nil)
	bench("Linked", selected, load(b, selected))
}
