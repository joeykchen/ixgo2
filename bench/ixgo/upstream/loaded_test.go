//go:build instruction

package upstream

import (
	"bytes"

	"testing"

	"github.com/goplus/ixgo"
)

// The upstream and ixgo2 formats are independent. This helper exports ixgo.
func exportProgram(t *testing.T, i *ixgo.Interp) ([]byte, diagnosticLoader) {
	t.Helper()
	b, err := i.ExportBytecode()
	if err != nil {
		t.Fatal(err)
	}
	data, err := b.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return data, b.Load
}

func exportSource(t *testing.T, file, src string, mode ixgo.Mode) ([]byte, diagnosticLoader) {
	t.Helper()
	i, e := ixgo.NewContext(mode).LoadInterp(file, src)
	if e != nil {
		t.Fatal(e)
	}
	defer i.UnsafeRelease()
	return exportProgram(t, i)
}

func readProgram(data []byte, validate bool) diagnosticLoader {
	return func(ctx *ixgo.Context) (*ixgo.Interp, error) {
		return ctx.LoadBytecode(bytes.NewReader(data), validate)
	}
}

func exported(t *testing.T, i *ixgo.Interp) diagnosticLoader {
	t.Helper()
	data, _ := exportProgram(t, i)
	return readProgram(data, true)
}

func TestReplayLoadedPanicParent(t *testing.T) {
	src := parentSource(t)
	i, err := ixgo.NewContext(ixgo.DisableMemo|ixgo.EnableBytecodeDispatch).LoadInterp(parentFile, src)
	if err != nil {
		t.Fatal(err)
	}
	defer i.UnsafeRelease()
	checkParent(t, src, ixgo.EnableBytecodeDispatch, exported(t, i))
}

func TestReplayLoadedFindMethod(t *testing.T) {
	p, pkg, i := lookupSource(t)
	loaded, err := exported(t, i)(ixgo.NewContext(lookupMode))
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.UnsafeRelease()
	checkLookup(t, p, pkg, loaded)
}

func TestReplayLoadedReleaseMethod(t *testing.T) {
	src, i := releaseSource(t)
	defer i.UnsafeRelease()
	b, err := i.ExportBytecode()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := b.Load(ixgo.NewContext(releaseMode))
	if err != nil {
		t.Fatal(err)
	}
	checkReleasedMethod(t, src, releasedReference(t, loaded))
}

func TestReplayLoadedZeroSizeGlobals(t *testing.T) {
	checkLoadedValues(t, zeroGlobalTest, "zero_globals.go", assertGlobalAddresses)
}

func TestReplayLoadedRuntimeNames(t *testing.T) {
	checkLoadedValues(t, runtimeNamesTest, "names.go", func(t *testing.T, i *ixgo.Interp) {
		got, err := runtimeValue(i)
		if err != nil || typedValue(got, len(got)) != wantRuntimeValue {
			t.Fatal(got, err)
		}
	})
}

func checkLoadedValues(t *testing.T, test, file string, check func(*testing.T, *ixgo.Interp)) {
	t.Helper()
	src := symbolSource(t, "bytecode_test.go", test)
	wire, _ := exportSource(t, file, src, bytecodeCheckMode)
	for _, validate := range []bool{true, false} {
		loaded, err := readProgram(wire, validate)(ixgo.NewContext(bytecodeCheckMode))
		if err != nil {
			t.Fatal(err)
		}
		defer loaded.UnsafeRelease()
		if err := loaded.RunInit(); err != nil {
			t.Fatal(err)
		}
		check(t, loaded)
	}
}
