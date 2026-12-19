package sql_test

import (
	native "database/sql"
	_ "embed"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/sql"
)

// This file also runs unchanged as a native Go program.
//
//go:embed testdata/main.go
var script string

func TestNull(t *testing.T) {
	b := sql.Bindings()
	p, err := compiler.Compile("main.go", script, b)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	clear(b)
	if _, err := x.LoadBytecode(wire); err == nil {
		t.Fatal("loaded without SQL bindings")
	}
	q, err := (x.LoadOptions{}).LoadBytecode(wire, sql.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	var want native.Null[int8]
	_ = want.Scan("128")
	for _, p := range []*x.Program{p, q} {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		failed, err := i.Bind("FailedScanValid")
		if err != nil {
			t.Fatal(err)
		}
		if valid, err := failed.Call(); err != nil || valid.Bool() != want.Valid {
			t.Fatalf("failed Scan valid=%v err=%v want %v", valid, err, want.Valid)
		}
		f, err := i.Bind("main")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Call(); err != nil {
			t.Fatal(err)
		}
	}
}
