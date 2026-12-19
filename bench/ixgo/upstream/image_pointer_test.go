//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedPointerArgs(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	t.Run("TestDescriptionSideEffectMetadata", func(t *testing.T) {
		src := symbolSource(t, "instruction_test.go", "TestDescriptionSideEffectMetadata")
		checkLoadedScript(t, "side_effect_metadata.go", src, mode|ixgo.EnableInstructionDescriptions, func(pair instructionPair) {
			var u, v int
			pair.run("store", &u, 5)
			pair.call("store", x.Pointer(&v), x.Int(5))
			if u != 5 || v != u {
				t.Fatal(u, v)
			}
			a, b := make(chan int, 1), make(chan int, 1)
			for _, n := range []int{42, 21} {
				pair.run("selectSend", a, n)
				pair.call("selectSend", x.Chan(b), x.Int(n))
			}
			if len(a) != 1 || len(b) != 1 {
				t.Fatal("missing send")
			}
			for _, want := range []int{42, 0} {
				got := pair.call("selectRecv", x.Chan(b)).Int()
				ref := pair.run("selectRecv", a)
				if got != want || got != ref {
					t.Fatal(ref, got)
				}
			}
		})
	})
	t.Run("TestNilPointerStoreDiagnostics", func(t *testing.T) {
		src := symbolSource(t, "execution_test.go", "TestNilPointerStoreDiagnostics")
		checkLoadedScript(t, nilStoreFile, src, mode, func(pair instructionPair) {
			nilStore := func(name string, args ...x.Value) {
				t.Helper()
				pair.panic(name, name, "invalid memory address or nil pointer dereference", nativeArgs(args), args...)
			}
			for range 3 {
				var a, b int
				pair.run("Computed", &a, 9)
				pair.call("Computed", x.Pointer(&b), x.Int(9))
				if a != 10 || a != b {
					t.Fatal(a, b)
				}
				nilStore("Computed", x.Pointer[int](nil), x.Int(2))
				nilStore("Constant", x.Pointer[int](nil))
				nilStore("Zero", x.AnyPointer(nil))
				nilStore("Object", x.Pointer[string](nil), x.String("value"))
				pair.checkLoadedInt("Recover", 42)
			}
		})
	})
	t.Run("TestStateEligibility", func(t *testing.T) {
		src := symbolSource(t, "memo/check_test.go", "TestStateEligibility")
		checkLoadedScript(t, "state.go", src, mode, func(p instructionPair) {
			u, v := 45.0, 45.0
			p.run("arithmetic", 4, 3.0, &u)
			p.call("arithmetic", x.Int(4), x.Float(3), x.Pointer(&v))
			if u != 42 || v != u {
				t.Fatal(u, v)
			}
			a, b := uint64(171), uint64(171)
			p.run("bits", uint64(3), &a)
			p.call("bits", x.Uint64(3), x.Pointer(&b))
			if a != 42 || a != b {
				t.Fatal(a, b)
			}
			i, j := 2, 2
			p.run("multiple", 3, &i, &i)
			p.call("multiple", x.Int(3), x.Pointer(&j), x.Pointer(&j))
			if i != 18 || i != j {
				t.Fatal(i, j)
			}
		})
	})
}
