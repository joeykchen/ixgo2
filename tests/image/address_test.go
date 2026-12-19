package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageHostAliases(t *testing.T) {
	const src = `package main
 func Run()int{A++; p:=&B; *p+=5; return 10*A+B}`
	n := 0
	p, err := compiler.Compile("shared.go", src, x.Bindings{"A": &n, "B": &n})
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	for _, bad := range []any{nil, (*int)(nil), new(byte), 1, func() int { return 1 }} {
		if _, err := (x.LoadOptions{}).LoadBytecode(data, x.Bindings{"A": &n, "B": bad}); err == nil {
			t.Fatalf("accepted %T", bad)
		}
	}
	for _, a := range []int{1, 3} {
		old := a
		b := 2
		q, err := (x.LoadOptions{}).LoadBytecode(data, x.Bindings{"A": &a, "B": &b})
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Run(t, q, "Run").Int(); got != 10*(old+1)+7 || a != old+1 || b != 7 || n != 0 {
			t.Fatal(got, a, b, n)
		}
		data = ixgotest.Marshal(t, q)
	}
	if got := ixgotest.Run(t, p, "Run").Int(); got != 66 || n != 6 {
		t.Fatal(got, n)
	}
}
