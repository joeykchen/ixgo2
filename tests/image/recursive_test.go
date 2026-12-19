package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageRecursiveViews(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Index map[string]*Node
	type Node struct { Back Index; Next *Node }
	func run()bool{
		m:=Index{}
		n:=&Node{Back:m}
		m["n"]=n
		t:=reflect.TypeOf(m)
		nv:=reflect.TypeOf(m["n"])
		return t.Elem()==nv && nv.Elem().Field(0).Type==t && nv.Elem().Field(1).Type==nv
	}`, nil)
	ixgotest.CheckScheduled(t, p, true)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		ixgotest.CheckScheduled(t, p, true)
	}
}

func TestImageRecursiveElements(t *testing.T) {
	for _, decl := range []string{
		"[]*Chain", "[1]*Chain", "map[string]*Chain", "chan *Chain", "*Chain",
	} {
		t.Run(decl, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "reflect"
			type Chain `+decl+`
			func run()bool{
				t:=reflect.TypeOf(new(Chain))
				e:=t.Elem().Elem()
				if t.Elem().Kind()==reflect.Pointer {return e==t.Elem()}
				return e==t
			}`, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}
