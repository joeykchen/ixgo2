package xgo_test

import (
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/xgo"
)

func TestModuleVersion(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": {Data: []byte("module app.test\ngo 1.21\n")},
		"main.xgo": {Data: []byte(`import "app.test/lib"
func root() int {
    var f func() int
    for i:=0;i<2;i++ { f=func() int{return i} }
    return f()
}
if lib.F() != 2 || root()!=2 { panic("expected shared loop variables") }`)},
		"lib/f.go": {Data: []byte(`package lib
func F() int {
    var f func() int
    for i:=0;i<2;i++ { f=func() int{return i} }
    return f()
}`)},
	}
	h := xgo.Host{Options: compiler.Options{UseModuleVersion: true}}
	checkMain(t)(h.CompileFS(root))
}
