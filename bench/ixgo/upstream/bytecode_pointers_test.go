package upstream

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Compare the observable script behavior. Private alias tables and the
// bytecode backend's liveness rows are outside the call contract.
func bytecodePointers(t *testing.T, test, file string, mode ixgo.Mode, bridge string) (*ixgo.Interp, *ixgo2.Func) {
	t.Helper()
	src := symbolSource(t, "bytecode_test.go", test)
	ref, err := ixgo.NewContext(ixgo.EnableBytecodeDispatch|mode).LoadInterp(file, src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	return ref, bindPointerCheck(t, file, src, bridge)
}

func bindPointerCheck(t *testing.T, file, src, bridge string) *ixgo2.Func {
	t.Helper()
	files, entry := map[string]string{file: src}, "Run"
	if bridge != "" {
		files["check.go"] = "package main\n" + bridge
		entry = "Check"
	}
	p, err := compiler.CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind(entry)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func assertGlobalAddresses(t *testing.T, ref *ixgo.Interp) {
	t.Helper()
	got, err := checkGlobalAddresses(ref)
	if err != nil || !slices.Equal(got, []bool{true, true, true}) {
		t.Fatalf("global address checks: %v %v", got, err)
	}
}

func TestReplayZeroSizeGlobals(t *testing.T) {
	ref, f := bytecodePointers(t, zeroGlobalTest, "zero_globals.go", ixgo.DisableMemo, zeroGlobalCheck)
	assertGlobalAddresses(t, ref)
	for _, budget := range []int{limit, 1} {
		v, err := invoke(f, budget)
		if err != nil || !reflect.DeepEqual(v.Interface(), []any{true, true, true}) {
			t.Fatalf("budget %d: globals=%v err=%v", budget, v.Interface(), err)
		}
	}
}

func TestReplayDispatchGCRows(t *testing.T) {
	ref, f := bytecodePointers(t, "TestBytecodeDispatchDefersGCRows", "export_gc_lazy.go", ixgo.ExperimentalSupportGC, "")
	n := 42
	want, err := ref.RunFunc("Run", &n)
	if err != nil || want != 42 {
		t.Fatalf("ixgo Run=%v err=%v", want, err)
	}
	checkArgument(t, f, want, func() ixgo2.Value { return ixgo2.Pointer(&n) })
}

const zeroGlobalTest = "TestBytecodeZeroSizeGlobals"

// Each pointer must address its corresponding global. Distinct zero-size
// objects may share an address. Keep script-only values in their own VM.
const zeroGlobalCheck = `
func Check() (bool, bool, bool) {
 a, b, c := Run()
 return a == &A, b == &B, c == &C
}
`

func checkGlobalAddresses(ref *ixgo.Interp) ([]bool, error) {
	values, err := ref.RunFunc("Run")
	if err != nil {
		return nil, err
	}
	got := values.(ixgo.Tuple)
	if len(got) != 3 {
		return nil, fmt.Errorf("got %d global addresses", len(got))
	}
	var result []bool
	for j, name := range []string{"A", "B", "C"} {
		addr, ok := ref.GetVarAddr(name)
		if !ok {
			return nil, fmt.Errorf("missing global %s", name)
		}
		result = append(result, got[j] == addr)
	}
	return result, nil
}

func TestReplayGlobalPointers(t *testing.T) {
	report := scanCorpus(t)
	r := replay(mainScript(t, report, "bytecode_test.go", zeroGlobalTest), report)
	checkSingleCall(t, r, "Run", []string{"(bool:true, bool:true, bool:true)"})
}
