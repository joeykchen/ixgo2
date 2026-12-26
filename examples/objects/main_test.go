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
	linked, err := (ixgo2.LoadOptions{}).LoadBytecode(selected, bindings)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		image   []byte
		program *ixgo2.Program
	}{
		{"Full", full, nil},
		{"Selected", selected, nil},
		{"Linked", selected, linked},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				program := tc.program
				if program == nil {
					program, err = (ixgo2.LoadOptions{}).LoadBytecode(tc.image, bindings)
					if err != nil {
						b.Fatal(err)
					}
				}
				client := new(customer)
				bill, err := open(program, client)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := bill.Call(ixgo2.Int(6)); err != nil {
					b.Fatal(err)
				}
				if client.book.Total != 42 {
					b.Fatal(client.book.Total)
				}
			}
			b.ReportMetric(float64(len(tc.image)), "bytes/image")
		})
	}
}
