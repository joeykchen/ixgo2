package xgofront

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
)

// Retain immutable values, never package scopes owned by the export cache.
type importConstant struct {
	name, typ string
	value     constant.Value
}

func snapshotConstants(pkg *types.Package) []importConstant {
	var out []importConstant
	for _, name := range pkg.Scope().Names() {
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if ok && c.Exported() {
			out = append(out, importConstant{name, types.TypeString(types.Unalias(c.Type()), nil), c.Val()})
		}
	}
	return out
}

// CheckImportConstants checks the parts of an archive or custom import also
// supplied by impl. A native package can bind a subset of the API. Constants
// can be folded before that selection, so shared names must still agree.
func (src *Source) CheckImportConstants(impl *types.Package) error {
	for _, want := range src.constants[impl.Path()] {
		got := impl.Scope().Lookup(want.name)
		if got == nil {
			continue
		}
		c, ok := got.(*types.Const)
		if !ok || types.TypeString(types.Unalias(c.Type()), nil) != want.typ || c.Val().Kind() != want.value.Kind() || !constant.Compare(c.Val(), token.EQL, want.value) {
			return fmt.Errorf("import %q: XGo constant %s %s=%s conflicts with SourcePackage %v", impl.Path(), want.name, want.typ, want.value, got)
		}
	}
	return nil
}
