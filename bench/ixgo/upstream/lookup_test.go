package upstream

import (
	"go/types"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const lookupMode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch | ixgo.SupportMultipleInterp
const lookupFile = "find_method.go"

func lookupSource(t *testing.T) (*ixgo2.Program, *types.Package, *ixgo.Interp) {
	t.Helper()
	src := symbolSource(t, "bytecode_test.go", lookupTest)
	// Use the source package for both interpreters, including a loaded reference.
	ctx := ixgo.NewContext(lookupMode)
	pkg, err := ctx.LoadFile(lookupFile, src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ctx.NewInterp(pkg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	return symbolProgram(t, lookupFile, src), pkg.Pkg, ref
}

func checkLookup(t *testing.T, p *ixgo2.Program, pkg *types.Package, ref *ixgo.Interp) {
	t.Helper()
	for _, m := range receiverInputs[lookupTest] {
		c := m.compare(p, pkg, ref)
		if classify(c) != "match" || !slices.Equal(c.Reference.Values, []string{"int:42"}) {
			t.Fatalf("%+v", c)
		}
	}
}

func TestReplayFindMethod(t *testing.T) {
	p, pkg, ref := lookupSource(t)
	checkLookup(t, p, pkg, ref)
}
