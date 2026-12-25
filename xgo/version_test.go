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

func TestExternalModuleVersion(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": {Data: []byte("module app.test\ngo 1.21\n")},
		"main.xgo": {Data: []byte(`import "app.test/lib"
if lib.F() != 1 { panic("expected external package") }`)},
		"lib/go.mod": {Data: []byte("module other.test")},
		"lib/lib.go": {Data: []byte("invalid")},
	}
	h := xgo.Host{Options: compiler.Options{UseModuleVersion: true}}
	h.Frontend.GoSources = func(name string) (map[string]string, map[string]string) {
		if name != "app.test/lib" {
			return nil, nil
		}
		return map[string]string{"lib.go": `package lib
func F() int { for range 1 { return 1 }; return 0 }`}, nil
	}
	checkMain(t)(h.CompileFS(root))
}
