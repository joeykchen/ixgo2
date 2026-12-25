//go:build ixgo2_noreflect

package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const nativeMethods = false

func TestNoReflectRequiresAdapter(t *testing.T) {
	const src = "package main;func run()int{return mix(40,2)}"
	fn := func(a int8, b uint64) int { return int(a) + int(b) }
	if _, err := compiler.Compile("x.go", src, x.Bindings{"mix": fn}); err == nil || !strings.Contains(err.Error(), "ixgo2_noreflect") {
		t.Fatal(err)
	}
	p, err := compiler.Compile("x.go", src, x.Bindings{"mix": x.HostSpec{GoFunc: fn, Invoke: func(f x.CallFrame) { f.SetInt(0, fn(int8(f.Int(0)), uint64(f.Int(1)))) }}})
	if err != nil {
		t.Fatal(err)
	}
	if v := ixgotest.Run(t, p, "run"); v.Int() != 42 {
		t.Fatal(v)
	}
}

func TestNoReflectRejectsBorrowedArguments(t *testing.T) {
	for _, fn := range []any{func([][]int) {}, func(map[string][]int) {}, func(*int) {}, func(chan int) {}} {
		_, err := compiler.Compile("host.go", "package p", x.Bindings{"F": fn})
		if err == nil || !strings.Contains(err.Error(), "ixgo2_noreflect") {
			t.Errorf("%T: %v", fn, err)
		}
	}
}
