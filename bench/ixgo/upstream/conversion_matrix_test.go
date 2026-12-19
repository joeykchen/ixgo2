package upstream

import (
	"go/types"
	"testing"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Main checks each conversion. Also check how the same aliases, defined
// types and exact constants appear to a host before and after reloading.
func TestReplayConversionMatrix(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		test  string
		count int
	}{{"TestOpTypeChange3", 17}, {"TestOpConvert", 30}} {
		scripts := scriptsFor(report, "interp_test.go", tc.test, "main")
		if len(scripts) != tc.count {
			t.Fatalf("%s: got %d scripts, want %d", tc.test, len(scripts), tc.count)
		}
		for _, src := range scripts {
			t.Run(tc.test+"/"+scriptID(src), func(t *testing.T) { checkConversion(t, src) })
		}
	}
}

func checkConversion(t *testing.T, src string) {
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := ixgo.NewInterp(ctx, pkg)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	if code, err := ref.RunMain(); code != 0 || err != nil {
		t.Fatal("ixgo", code, err)
	}
	scope := pkg.Pkg.Scope()
	prog := symbolProgram(t, "main.go", src)
	for _, p := range []*ixgo2.Program{prog, cachedProgram(t, prog)} {
		for _, name := range scope.Names() {
			switch scope.Lookup(name).(type) {
			case *types.TypeName:
				want, found := ref.GetType(name)
				got, ok := p.Type(name)
				if !found || !ok || got.String() != want.String() || got.Name() != want.Name() || got.PkgPath() != want.PkgPath() || got.Comparable() != want.Comparable() {
					t.Fatalf("type %s: ixgo2=%v, ixgo=%v", name, got, want)
				}
			case *types.Const:
				want, found := ref.GetConst(name)
				got, ok := p.Const(name)
				if !found || !ok || got.Kind() != want.Kind() || got.ExactString() != want.ExactString() {
					t.Fatalf("const %s: ixgo2=%v, ixgo=%v", name, got, want)
				}
			}
		}
		for _, budget := range []int{limit, 1} {
			if err := runHosted(t, p, budget, false); err != nil {
				t.Fatal("ixgo2", budget, err)
			}
		}
	}
}
