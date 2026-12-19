package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/testdata/foo/v2"
	"github.com/goplus/ixgo/testdata/namedmap"
	"github.com/goplus/ixgo/testdata/unknownpkg"
	x "github.com/joeykchen/ixgo2/runtime"
)

type Holder struct {
	A foo.T
	B othername.U
}

const (
	fooPath   = "github.com/goplus/ixgo/testdata/foo/v2"
	otherPath = "github.com/goplus/ixgo/testdata/unknownpkg"
)

var typePackages = []*ixgo.Package{
	{Name: "namedmap", Path: reflect.TypeFor[namedmap.Values]().PkgPath(), NamedTypes: map[string]reflect.Type{
		"Values": reflect.TypeFor[namedmap.Values](), "Element": reflect.TypeFor[namedmap.Element](),
	}},
	{Name: "foo", Path: fooPath, NamedTypes: map[string]reflect.Type{"T": reflect.TypeFor[foo.T]()}},
	{Name: "othername", Path: otherPath, NamedTypes: map[string]reflect.Type{"U": reflect.TypeFor[othername.U]()}},
	{Name: "upstream", Path: reflect.TypeFor[Holder]().PkgPath(), NamedTypes: map[string]reflect.Type{"Holder": reflect.TypeFor[Holder]()}, Deps: map[string]string{fooPath: "foo", otherPath: "othername"}},
}

func init() {
	for _, pkg := range typePackages {
		ixgo.RegisterPackage(pkg)
	}
}

// Exercise the recursive relationship and nested imports from rtypes_test.go
// through an actual script. Back contributes its signature only.
func TestReplayHostTypes(t *testing.T) {
	const source = `package main
import (
	"reflect"
	holder "github.com/joeykchen/ixgo2/bench/ixgo/upstream"
	"github.com/goplus/ixgo/testdata/foo/v2"
	"github.com/goplus/ixgo/testdata/namedmap"
	"github.com/goplus/ixgo/testdata/unknownpkg"
)
func roundtrip(e namedmap.Element) namedmap.Values { return namedmap.Values{"ok":e} }
func run()bool{
	h:=holder.Holder{A:foo.T{N:40},B:othername.U{N:2}}
	m:=roundtrip(namedmap.Element{})
	e,ok:=m["ok"]
	_,bad:=m["missing"]
	typ:=reflect.TypeOf(m)
	return h.A.N+h.B.N==42 && ok && !bad && e==(namedmap.Element{}) &&
		typ.Name()=="Values" && typ.Elem()==reflect.TypeOf(e)
}`
	want, err := loadReference(t, source).RunFunc("run")
	if err != nil || want != true {
		t.Fatal(want, err)
	}
	hosts := x.Bindings{"host.Back": reflect.TypeOf(namedmap.Element.Back)}
	for _, pkg := range typePackages {
		for name, typ := range pkg.NamedTypes {
			hosts[pkg.Path+"."+name] = typ
		}
	}
	eachCallbackProgram(t, source, `import "host";var check host.Back = roundtrip`, hosts, func(t *testing.T, i *x.Instance, budget int) {
		got, err := instructionCall(t, i, budget, "run")
		if err != nil || got.Bool() != want {
			t.Fatal(got, err)
		}
	})
}
