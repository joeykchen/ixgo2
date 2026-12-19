package crypto_test

import (
	_ "embed"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/crypto"
	sample "github.com/joeykchen/ixgo2/stdlib/crypto/testdata"
)

//go:embed testdata/sample.go
var script string

func TestBindings(t *testing.T) {
	p, err := compiler.Compile("sample.go", script, crypto.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	code, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(code, crypto.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Sample": sample.Sample(), "Digest": sample.Digest(), "Invalid": sample.Invalid()}
	for _, prog := range []*x.Program{p, q} {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		bind := func(name string) *x.Func {
			f, err := i.Bind(name)
			if err != nil {
				t.Fatal(err)
			}
			f.Budget = 1
			return f
		}
		for name, result := range want {
			f := bind(name)
			got, err := f.Call()
			for n := 0; n < 5000 && err == x.ErrBudget; n++ {
				got, err = f.Resume()
			}
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got.Text() != result {
				t.Fatalf("%s: got %q, want %q", name, got.Text(), result)
			}
		}
		if n, _ := i.Global("Calls"); n.Int() != sample.Calls {
			t.Fatalf("factory called %d times, want %d", n.Int(), sample.Calls)
		}
		f := bind("Slow")
		_, err = f.Call()
		for n := 0; n < 500 && err == x.ErrBudget; n++ {
			if v, _ := i.Global("Visits"); v.Int() == 1 {
				break
			}
			_, err = f.Resume()
		}
		if v, _ := i.Global("Visits"); v.Int() != 1 || err != x.ErrBudget {
			t.Fatal(v, err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
}
