package language_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestLargeArrayDefer(t *testing.T) {
	p := ixgotest.Compile(t, `
 var g [65536]int
 func run()(n int) {
   g[65535]++
   var v [100000]int
   v[99999]=g[65535]
   defer func(){
     var a [100000]int
     a[99999]=v[99999]+recover().(int)
     n=a[99999]+len(a)+len(g)
   }()
   panic(41)
 }`, nil)
	for j := 0; j < 2; j++ {
		f := ixgotest.Func(t, p, "run")
		if got := ixgotest.Call(t, f).Int(); got != 165578 {
			t.Fatal(got)
		}
	}

}

func TestLargeByteArray(t *testing.T) {
	p := ixgotest.Compile(t, `
 type octet=byte
 func run()int{
   p:=new([10<<20]octet)
   p[len(p)-1]=42
   return int(p[:][len(p)-1])+len(p)
 }`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != (10<<20)+42 {
		t.Fatal(got)
	}
	for _, typ := range []string{"[1<<24]byte", "[(1<<24)+1]byte", "[(1<<22)+1]int"} {
		if _, err := compiler.Compile("size.go", "package main;var x "+typ, nil); err == nil || !strings.Contains(err.Error(), "array length") {
			t.Fatalf("%s: %v", typ, err)
		}
	}
}
