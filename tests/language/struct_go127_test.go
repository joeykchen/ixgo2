//go:build go1.27

package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestEmbeddedLiteralPaths(t *testing.T) {
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, `
        type Base[T any] struct { N T; Item any }
        type Middle struct { Base[int]; Name string }
        type Outer struct { Middle; Done bool }
        func read() bool {
            order:=0
            next:=func()int{order++;return order}
            a:=Outer{N:next(), Done:true, Item:next(), Name:"outer"}
            b:=a
            b.N=5
            return a.N==1 && a.Item.(int)==2 && a.Done && b.Name=="outer" && order==2
        }
    `, nil), "read")
}
