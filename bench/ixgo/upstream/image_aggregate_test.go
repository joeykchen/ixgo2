//go:build instruction

package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
)

// Keep script-only pointers in their VM. Compare each loaded address with
// the corresponding global; Go permits zero-sized addresses to coincide.
func TestReplayLoadedAggregateGlobals(t *testing.T) {
	const file = "zero_globals.go"
	src := symbolSource(t, "bytecode_test.go", zeroGlobalTest)
	checkLoadedAggregates(t, file, src, zeroGlobalCheck, bytecodeCheckMode, func(pair instructionPair) {
		assertGlobalAddresses(t, pair.ref)
		v := pair.call("Check")
		if !reflect.DeepEqual(v.Interface(), []any{true, true, true}) {
			t.Fatal(v)
		}
	})
}

func TestReplayLoadedArrayFields(t *testing.T) {
	const mode = ixgo.EnableBytecodeDispatch | ixgo.EnableCachedReg
	src := symbolSource(t, fieldCacheFile, fieldCacheTest)
	checkLoadedAggregates(t, "items.go", src, fieldCacheCheck, mode, func(pair instructionPair) {
		for _, args := range fieldCacheProbe().bound {
			want, err := observeFieldCache(pair.ref, args)
			if err != nil {
				t.Fatal(err)
			}
			got := pair.call("Check", args...).Interface()
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("ixgo2: %v, ixgo: %v", got, want)
			}
		}
	})
}

func checkLoadedAggregates(t *testing.T, file, src, probe string, mode ixgo.Mode, check func(instructionPair)) {
	t.Helper()
	wire, _ := exportSource(t, file, src, mode)
	p, e := compiler.CompileFiles(map[string]string{file: src, "check.go": "package main\n" + probe}, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, budget := range []int{limit, 1} {
		p = cachedProgram(t, p)
		check(loadedPair(t, wire, mode, p, budget))
	}
}
