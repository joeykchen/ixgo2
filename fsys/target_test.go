package fsys

import (
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
)

func TestTarget(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": source("module app.test"),
		"main.go": source(`package main
import ("runtime"; "app.test/lib")
func Result() string { return OS+"/"+lib.Arch+" "+runtime.GOOS+"/"+runtime.GOARCH }`),
		"cgo.go":        source("//go:build cgo\n\nbroken"),
		"lib/unused.go": source("//go:build !feature\n\nbroken"),
	}
	targets := []compiler.Target{{}, {GOOS: "js", GOARCH: "wasm"}, {GOOS: "linux", GOARCH: "amd64"}}
	for _, target := range append(targets[1:], compiler.Target{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}) {
		root["os_"+target.GOOS+".go"] = source("package main; const OS = \"" + target.GOOS + "\"")
		root["lib/arch_"+target.GOARCH+".go"] = source("package lib; const Arch = \"" + target.GOARCH + "\"")
	}
	for _, target := range targets {
		t.Run(target.GOOS+"-"+target.GOARCH, func(t *testing.T) {
			t.Parallel()
			p, err := CompileWithOptions(root, nil, compiler.Options{Target: target, BuildTags: []string{"feature"}})
			if err != nil {
				t.Fatal(err)
			}
			want := target.GOOS + "/" + target.GOARCH
			if target == (compiler.Target{}) {
				want = runtime.GOOS + "/" + runtime.GOARCH
			}
			checkReloadedResult(t, p, want+" "+want)
		})
	}
}

func TestUnsupportedTarget(t *testing.T) {
	for _, target := range []compiler.Target{{GOOS: "linux"}, {GOARCH: "wasm"}, {GOOS: "js", GOARCH: "arm64"}} {
		opt := compiler.Options{Target: target}
		if _, err := opt.CompileFiles(map[string]string{"main.go": "package main"}, nil); err == nil {
			t.Errorf("unsupported target accepted: %+v", target)
		}
	}
}
