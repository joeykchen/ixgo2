package fsys

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestModuleVersion(t *testing.T) {
	root := fstest.MapFS{
		"main.go": source(`package main
import "example.org/app/lib"
func Result() string {
    var f [3]func() int
    for i:=0; i<3; i++ { f[i]=func() int{return i} }
    if f[0]()==3 && f[1]()==3 && f[2]()==3 { return "old"+lib.Loop()+modern() }
    if f[0]()==0 && f[1]()==1 && f[2]()==2 { return "new"+lib.Loop()+modern() }
    return "unexpected"
}`),
		"lib/lib.go": source(`package lib
func Loop() string {
    var ptr [3]*int
    for i, n := range []int{1,2,3}{ ptr[i]=&n }
    if ptr[0]==ptr[1] && *ptr[0]==3 {return "old"}
    if ptr[0]!=ptr[1] && *ptr[0]==1 {return "new"}
    return "unexpected"
}`),
		"modern.go": source(`//go:build go1.22

package main
func modern() string {
    var ptr [3]*int
    for i := range 3 { ptr[i]=&i }
    if *ptr[0]==0 && *ptr[1]==1 && *ptr[2]==2 { return "new" }
    return "unexpected"
}`),
	}
	for _, tc := range []struct {
		goVersion string
		use       bool
		want      string
	}{
		{"1.21", true, "oldoldnew"},
		{"1.22", true, "newnewnew"},
		{"1.21", false, "newnewnew"},
		{"1.21.1", true, "oldoldnew"},
	} {
		root["go.mod"] = source("module example.org/app\ngo " + tc.goVersion + "\n")
		p, err := CompileWithOptions(root, nil, compiler.Options{UseModuleVersion: tc.use})
		if err != nil {
			t.Fatal(err)
		}
		checkReloadedResult(t, p, tc.want)
	}
}

func TestModuleLanguageCheck(t *testing.T) {
	root := fstest.MapFS{
		"go.mod":  source("module app.test\ngo 1.21\n"),
		"main.go": source("package main; func Run() { for range 3 {} }"),
	}
	opt := compiler.Options{UseModuleVersion: true}
	if _, err := CompileWithOptions(root, nil, opt); err == nil || !strings.Contains(err.Error(), "go1.22") {
		t.Fatalf("old module accepted integer range: %v", err)
	}
	root["go.mod"] = source("module app.test\ngo 1.99\n")
	if _, err := CompileWithOptions(root, nil, opt); err == nil || !strings.Contains(err.Error(), "go1.99") {
		t.Fatalf("future module: %v", err)
	}
	delete(root, "go.mod")
	if _, err := CompileWithOptions(root, nil, opt); err != nil {
		t.Fatal(err)
	}
}

func TestLoopStorage(t *testing.T) {
	root := fstest.MapFS{
		"main.go": source(`package main
import "app.test/lib"
func Result() string {
    var a,b [2]func() int
    var i, x int
    for i = 0; i<2; i++ { a[i] = func() int {return i} }
    for i, x = range []int{7,8} { b[i] = func() int{return x} }
    if a[0]()!=1 || a[1]()!=1 || b[0]()!=8 || b[1]()!=8 { panic("assignment") }
    var ptr [2][2]*int
    for n:=0;n<2;n++ {
        for k,v := range []int{n,n+1} { ptr[n][k]=&v }
    }
    if ptr[0][0]==ptr[1][0] { panic("nested loop entries shared") }
    if ptr[0][0]==ptr[0][1] {return "old"+lib.Generic(0)}
    return "new"+lib.Generic(0)
}`),
		"lib/lib.go": source(`package lib
func Generic[T any](x T) string {
    var f [2]func() int
    for i:=0;i<2;i++ { f[i]=func() int{return i}; continue }
    if f[0]()==2 && f[1]()==2 { return "old" }
    if f[0]()==0 && f[1]()==1 { return "new" }
    return "unexpected"
}`),
	}
	for version, want := range map[string]string{"1.21": "oldold", "1.22": "newnew"} {
		root["go.mod"] = source("module app.test\ngo " + version + "\n")
		p, err := CompileWithOptions(root, nil, compiler.Options{UseModuleVersion: true})
		if err != nil {
			t.Fatal(err)
		}
		checkReloadedResult(t, p, want)
	}
}

func TestFileVersionAndExplicitBindings(t *testing.T) {
	root := fstest.MapFS{
		"main.go": source(`//go:build go1.21

package main
import "app.test/lib"
func Result() string {
    var f func() int
    for i:=0; i<2; i++ { f=func() int {return i} }
    if f()!=2 {return "wrong file version"}
    return lib.Current()
}`),
	}
	bindings := ixgo2.Bindings{"app.test/lib": ixgo2.SourcePackage{"lib.go": `package lib
func Current() string {for range 1 {return "ok"}; return "unexpected"}`}}
	for _, version := range []string{"1.21", "1.22"} {
		root["go.mod"] = source("module app.test\ngo " + version + "\n")
		p, err := CompileWithOptions(root, bindings, compiler.Options{UseModuleVersion: true})
		if err != nil {
			t.Fatal(err)
		}
		checkReloadedResult(t, p, "ok")
	}
}

func TestFileVersionWithoutModule(t *testing.T) {
	p, err := compiler.CompileFiles(map[string]string{
		"old.go": `//go:build go1.21

package main
func loop[T any](s []T) int {
    var f func() int
    for i := range s {
        if i == 0 { f = func() int { return i } }
    }
    return f()
}
func first() int {
    var f func() int
    for i:=0;i<3;i++ { if i==0 {f=func() int{return i}} }
    return f()
}`,
		"main.go": `package main
func Result() string {
    var f func() int
    for i:=0;i<3;i++ { if i==0 {f=func() int{return i}} }
    if first()!=3 || loop([]int{1,2,3})!=2 || f()!=0 {return "wrong version"}
    return "ok"
}`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkReloadedResult(t, p, "ok")
}
