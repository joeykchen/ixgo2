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
