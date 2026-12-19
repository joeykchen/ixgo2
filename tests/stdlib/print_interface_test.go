package stdlib_test

import (
	"bytes"
	"regexp"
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
