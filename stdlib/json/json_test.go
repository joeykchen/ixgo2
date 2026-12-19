//go:build go1.27

package json_test

import (
	_ "embed"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/json"
)

//go:embed testdata/text.go
var text string

func TestText(t *testing.T) { run(t, text) }

func programs(t *testing.T, src string) []*x.Program {
	t.Helper()
	p, err := compiler.Compile("main.go", src, json.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, json.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	return []*x.Program{p, q}
}

func bind(t *testing.T, p *x.Program) (*x.Instance, *x.Func) {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	return i, f
}

func run(t *testing.T, src string) {
	t.Helper()
	for _, p := range programs(t, src) {
		for _, budget := range []int{x.DefaultBudget, 1} {
			_, f := bind(t, p)
			f.Budget = budget
			_, err := f.Call()
			for n := 0; n < 100000 && err == x.ErrBudget; n++ {
				_, err = f.Resume()
			}
			if err != nil {
				t.Fatalf("budget %d: %v", budget, err)
			}
		}
	}
}

//go:embed testdata/value.go
var value string

func TestValue(t *testing.T) { run(t, value) }

func TestCancelCodec(t *testing.T) {
	const src = `package main
 import "encoding/json/v2"
 var steps int
 func main(){
   m:=json.MarshalFunc[string](func(s string)([]byte,error){
      for steps < 1000 {steps++}
      return []byte("true"),nil
   })
   json.Marshal("x",json.WithMarshalers(m))
 }`
	for _, p := range programs(t, src) {
		i, f := bind(t, p)
		f.Budget = 1
		_, err := f.Call()
		for n := 0; n < 1000 && err == x.ErrBudget; n++ {
			v, _ := i.Global("steps")
			if v.Int() > 0 {
				break
			}
			_, err = f.Resume()
		}
		v, _ := i.Global("steps")
		if err != x.ErrBudget || v.Int() != 1 {
			t.Fatalf("steps=%d err=%v", v.Int(), err)
		}
		if err = f.Cancel(); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Resume(); err != x.ErrIdle {
			t.Fatalf("resume after cancellation: %v", err)
		}
	}
}
