package stdlib_test

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestBuiltinInterfaceWords(t *testing.T) {
	const src = `
 import "fmt"
 func run(){
	var v any="text"
	var z any
	println("head",v,z)
	fmt.Println(v)
 }
 `
	var out bytes.Buffer
	want := regexp.MustCompile(`^head \(0x[0-9a-f]+,0x[0-9a-f]+\) \(0x0,0x0\)\ntext\n$`)
	for _, bindings := range []x.Bindings{x.PrintBindings(&out), x.PrintAnyBindings(&out)} {
		out.Reset()
		p := ixgotest.Compile(t, src, bindings)
		ixgotest.Run(t, p, "run")
		if !want.Match(out.Bytes()) {
			t.Fatal(out.String())
		}
	}
}

func TestPrintAddresses(t *testing.T) {
	const src = `
	import ("fmt"; "unsafe")
	type Node struct{ next *Node }
	func (*Node) String() string { panic("unexpected String") }
	func run() string {
		var p *Node
		var q unsafe.Pointer
		println(p, q)
		p = new(Node)
		q = unsafe.Pointer(p)
		defer println(p, q)
		println(p, q)
		return fmt.Sprintf("%%p %p %p %T %p %p %v %v", p, q, p, any(p), any(q), q, unsafe.Pointer(nil))
	}`
	var out bytes.Buffer
	b := x.PrintBindings(&out)
	p := ixgotest.Compile(t, src, b)
	address := regexp.MustCompile(`0x[1-9a-f][0-9a-f]*`)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		out.Reset()
		got := ixgotest.Run(t, prog, "run").Text()
		token := address.FindString(got)
		if token == "" {
			t.Fatalf("missing pointer address in %q", got)
		}
		pair := token + " " + token
		if got != "%p "+pair+" *main.Node "+pair+" "+token+" <nil>" || out.String() != "0x0 0x0\n"+strings.Repeat(pair+"\n", 2) {
			t.Fatalf("fmt=%q println=%q", got, out.String())
		}
	}
}

func TestPrintInterfaceAddress(t *testing.T) {
	testFormat(t, ixgotest.Compile(t, `
		import "fmt"
		func run() string {
			var p *int
			var v any
			return fmt.Sprintf("%p %p %p", any(p), v, any(42))
		}`, nil), "0x0 %!p(<nil>) %!p(int=42)")
}

func TestPrintContainerAddresses(t *testing.T) {
	ixgotest.CheckBoundString(t, `
		import "fmt"
		type T struct{ p *int }
		func run() string {
			var m map[int]T
			var s []T
			var c chan T
			nilText := fmt.Sprintf("%p %p %p", m, s, c)
			m, s, c = make(map[int]T), make([]T, 1), make(chan T)
			for _, v := range []any{m, s, c} {
				p := fmt.Sprintf("%p", v)
				if p == "0x0" || p[:2] != "0x" || p != fmt.Sprintf("%p", v) {
					return "bad address: " + p
				}
			}
			return nilText
		}`, nil, "0x0 0x0 0x0")
}

func TestPrintHostPointer(t *testing.T) {
	p := ixgotest.Compile(t, `
	import "fmt"
	func run(p *int, v any) string { return fmt.Sprintf("%p %v %p", p, p, v) }
	`, nil)
	n := 1
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		f := ixgotest.Func(t, prog, "run")
		got := strings.Fields(ixgotest.Call(t, f, x.Pointer(&n), x.Any(&n)).Text())
		if len(got) != 3 || got[0] != got[1] || got[0] != got[2] || got[0] == fmt.Sprintf("%p", &n) || got[0] == "0x0" {
			t.Fatalf("host pointer: %q", got)
		}
		if nilText := ixgotest.Call(t, f, x.Pointer[int](nil), x.Any((*int)(nil))).Text(); nilText != "0x0 <nil> 0x0" {
			t.Fatalf("nil host pointer: %q", nilText)
		}
	}
}
