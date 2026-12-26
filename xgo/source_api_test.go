package xgo

import (
	"go/constant"
	"go/types"
	"strings"
	"testing"
)

func TestCheckDeclarationReportsConstantConflict(t *testing.T) {
	api := types.NewPackage("example.test/api", "api")
	impl := types.NewPackage("example.test/api", "api")
	api.Scope().Insert(types.NewConst(0, api, "Value", types.Typ[types.Int], constant.MakeInt64(1)))
	impl.Scope().Insert(types.NewConst(0, impl, "Value", types.Typ[types.Int], constant.MakeInt64(2)))

	err := checkSourceAPI(impl, api)
	if err == nil || !strings.Contains(err.Error(), "Value=1") || !strings.Contains(err.Error(), "Value=2") {
		t.Fatalf("constant conflict = %v", err)
	}
}

func TestDifferingFileReturnsSortedPath(t *testing.T) {
	a := map[string]string{"same.go": "package p", "z.go": "old"}
	b := map[string]string{"same.go": "package p", "a.go": "new", "z.go": "new"}
	if got := differingFile(a, b); got != "a.go" {
		t.Fatalf("differing file = %q, want a.go", got)
	}
	if got := differingFile(a, map[string]string{"same.go": "package p", "z.go": "old"}); got != "" {
		t.Fatalf("identical files differ at %q", got)
	}
}
