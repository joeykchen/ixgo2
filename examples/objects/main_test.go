package main

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestObjectIsolation(t *testing.T) {
	p, err := compiler.Compile("invoice.go", script, Bindings())
	if err != nil {
		t.Fatal(err)
	}
	image, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (ixgo2.LoadOptions{}).LoadBytecode(image, Bindings())
	if err != nil {
		t.Fatal(err)
	}
	// Attach all three clients before the first call so a shared handle
	// would redirect every credit to the last ledger.
	var clients [3]customer
	var bills [3]*ixgo2.Func
	for n, program := range []*ixgo2.Program{p, p, q} {
		clients[n].book.Total = n
		bills[n], err = open(program, &clients[n])
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []struct{ client, hours int }{{0, 2}, {2, 1}, {1, 3}, {0, 4}} {
		if _, err := bills[item.client].Call(ixgo2.Int(item.hours)); err != nil {
			t.Fatal(err)
		}
	}
	for n, want := range []int{42, 22, 9} {
		if got := clients[n].book.Total; got != want {
			t.Errorf("client %d total = %d, want %d", n, got, want)
		}
	}
}
