package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/runtime"
)

func TestCompileBindingsSplitSourcesOwnsInputOnFirstSource(t *testing.T) {
	source := runtime.SourcePackage{"pkg.go": "package pkg"}
	hosts := runtime.Bindings{"pkg": source, "host.Value": 1}
	b := compileBindings{hosts: hosts}
	if err := b.splitSources(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hosts["pkg"]; !ok {
		t.Fatal("splitSources mutated the caller's bindings")
	}
	if _, ok := b.hosts["pkg"]; ok {
		t.Fatal("source package remains in host bindings")
	}
	if got := b.sources["pkg"]["pkg.go"]; got != "package pkg" {
		t.Fatalf("source package = %q", got)
	}
}

func TestCompileBindingsSplitSourcesKeepsNativeOnlyBindings(t *testing.T) {
	hosts := runtime.Bindings{"host.Value": 1}
	b := compileBindings{hosts: hosts}
	if err := b.splitSources(); err != nil {
		t.Fatal(err)
	}
	if b.sources != nil {
		t.Fatalf("sources = %#v, want nil", b.sources)
	}
	if b.hosts["host.Value"] != 1 {
		t.Fatalf("native binding = %#v", b.hosts["host.Value"])
	}
}
