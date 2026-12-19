package main

import (
	"testing"

	"github.com/joeykchen/ixgo2/examples/autobind/ledger"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestLedger(t *testing.T) {
	total, err := run()
	if err != nil || total != 42 {
		t.Fatalf("got %d, %v; want 42", total, err)
	}
}

func TestLedgerImageRebind(t *testing.T) {
	original := &ledger.Ledger{Total: 1}
	p, err := ledgerHost(original).CompileFS(scripts)
	if err != nil {
		t.Fatal(err)
	}
	image, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	current := &ledger.Ledger{Total: 5}
	q, err := ledgerHost(current).LoadBytecode(image)
	if err != nil {
		t.Fatal(err)
	}
	i, err := q.New()
	if err != nil {
		t.Fatal(err)
	}
	if code, err := i.RunMain(); err != nil || code != 0 {
		t.Fatalf("exit %d, %v", code, err)
	}
	if original.Total != 1 || current.Total != 47 {
		t.Fatalf("got original %d, current %d", original.Total, current.Total)
	}
}
