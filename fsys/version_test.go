package fsys

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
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
