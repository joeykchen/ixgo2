package stdlib_test

import (
	"io/fs"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type recursiveIndex map[string]*indexNode
type indexNode struct {
	Back recursiveIndex
	Out  chan<- int
	In   <-chan int
}

func (recursiveIndex) Hidden() {}

func TestHostTypeBindings(t *testing.T) {
	h := x.Bindings{
		"host.Index":    reflect.TypeFor[recursiveIndex](),
		"another.Alias": reflect.TypeFor[recursiveIndex](),
		"another.Node":  reflect.TypeFor[indexNode](),
	}
	p := ixgotest.Compile(t, `import ("host";"another")
	func run()bool{
		q:=make(chan int,1)
		m:=make(host.Index)
		n:=&another.Node{Back:m,Out:q,In:q}
		m["x"]=n
		var alias another.Alias=m["x"].Back
		alias["x"].Out<-42
		return <-n.In==42 && alias["x"]==n
	}`, h)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		ixgotest.CheckScheduled(t, prog, true)
	}
	for _, body := range []string{
		"m.Hidden()",
		"m[\"x\"].In <- 1",
		"_ = <-m[\"x\"].Out",
		"var _ host.Node",
	} {
		if _, err := compiler.Compile("test.go", `package main; import "host"; func bad(m host.Index){`+body+`}`, h); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

func TestHostTypeLibraryAlias(t *testing.T) {
	p := ixgotest.Compile(t, `import "io/fs"
	func run()bool{
		var v fs.FileMode=Mode(0644)
		return v==0644
	}`, x.Bindings{"Mode": reflect.TypeFor[fs.FileMode]()})
	ixgotest.CheckScheduled(t, p, true)
}
