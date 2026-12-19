package frontend_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestSourcePackagePatch(t *testing.T) {
	const src = `package main
 import "alias.test/base"
 func run()int{
   v:=base.Wrap(2)
   return base.Total*100+v.Read()
 }`
	hosts := x.Bindings{
		"alias.test/base": x.SourcePackage{"base.go": `package base
 var Total=1
 type T struct { X int }
 func(t T)Read()int{return t.X}
 func init(){Total++}`},
		"other": x.SourcePackage{"other.go": `package other
 func Add(a,b int)int{return a+b}`},
	}
	opt := compiler.Options{Patches: map[string]x.SourcePackage{
		"alias.test/base": {"patch.go": `package base
 import ("alias.test/base";"other")
 type Alias = base.T
 func init(){base.Total++}
 func Wrap[N ~int](v N)Alias{return Alias{other.Add(int(v),base.Total)}}`},
		"unused": {"bad.go": "bad source"},
	}}
	p, err := opt.CompileFiles(map[string]string{"p.go": src}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	ixgotest.CheckScheduled(t, p, 305)
	if _, err = compiler.Compile("p.go", src, hosts); err == nil {
		t.Fatal("patch leaked into base")
	}
}
func TestInvalidSourcePackagePatch(t *testing.T) {
	hosts := x.Bindings{"p": x.SourcePackage{"p.go": "package p; var N=3"}, "q": x.SourcePackage{"q.go": `package q;import _ "p"`}}
	for _, tc := range []struct{ src, want string }{
		{"package other", "package p"},
		{"package p;var N=4", "redeclared"},
		{`package p;import _ "q"`, "cycle"},
		{"package p;func (", "patch.go"},
		{"", "empty patch"},
	} {
		files := x.SourcePackage{}
		if tc.src != "" {
			files["patch.go"] = tc.src
		}
		opt := compiler.Options{Patches: map[string]x.SourcePackage{"p": files}}
		_, err := opt.CompileFiles(map[string]string{"p.go": `package main;import _ "p"`}, hosts)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.src, err)
		}
	}
}
