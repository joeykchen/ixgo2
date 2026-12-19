package frontend_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImportReadiness(t *testing.T) {
	// The patch blocks a until b finishes. Then a must run before z.
	bindings := x.Bindings{
		"logbook": x.SourcePackage{"l.go": "package logbook; var S string"},
		"a": x.SourcePackage{
			"first.go": `package a; import "logbook"; func init(){logbook.S+="a"}`,
			"other.go": `package a; import _ "logbook"`,
		},
		"b": x.SourcePackage{"b.go": `package b; import "logbook"; func init(){logbook.S+="b"}`},
		"z": x.SourcePackage{"z.go": `package z; import "logbook"; func init(){logbook.S+="z"}`},
	}
	opt := compiler.Options{Patches: map[string]x.SourcePackage{"a": {
		"patch.go": `package a; import (_ "b"; "logbook");func init(){logbook.S+="!"}`,
	}}}
	files := map[string]string{"m.go": `package main;import (_ "z";_ "a";"logbook"); func Order() string { return logbook.S }`}
	p, err := opt.CompileFiles(files, bindings)
	if err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Run(t, p, "Order").Text(); got != "ba!z" {
		t.Fatal(got)
	}
}
