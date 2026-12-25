package xgofront

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"

	xast "github.com/goplus/xgo/ast"
)

type importConstant struct {
	name, typ string
	value     constant.Value
}

func (g *exportGraph) snapshotConstants(path string, pkg *types.Package) []importConstant {
	if g != nil {
		if saved, ok := g.constants[path]; ok {
			return saved
		}
	}
	var out []importConstant
	for _, name := range pkg.Scope().Names() {
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if ok && c.Exported() {
			out = append(out, importConstant{name, types.TypeString(types.Unalias(c.Type()), nil), c.Val()})
		}
	}
	if g != nil {
		if g.constants == nil {
			g.constants = make(map[string][]importConstant)
		}
		g.constants[path] = out
	}
	return out
}

// CheckImportConstants checks the parts of an archive or custom import also
// supplied by impl. A native package can bind a subset of the API. Constants
// can be folded before that selection, so shared names must still agree.
func (src *Source) CheckImportConstants(impl *types.Package) error {
	for _, want := range src.constants[impl.Path()] {
		if err := want.check(impl); err != nil {
			return err
		}
	}
	return nil
}

func (want importConstant) check(pkg *types.Package) error {
	got := pkg.Scope().Lookup(want.name)
	if got == nil {
		return nil
	}
	c, ok := got.(*types.Const)
	if !ok {
		return fmt.Errorf("import %q: XGo constant %s conflicts with SourcePackage %v", pkg.Path(), want.name, got)
	}
	// ixgo2gen's literals option intentionally strips the native type.
	t := types.Unalias(c.Type())
	basic, _ := t.(*types.Basic)
	untyped := basic != nil && basic.Info()&types.IsUntyped != 0
	sameType := untyped || types.TypeString(t, nil) == want.typ
	if sameType && c.Val().Kind() == want.value.Kind() && constant.Compare(c.Val(), token.EQL, want.value) {
		return nil
	}
	return fmt.Errorf("import %q: XGo constant %s %s=%s conflicts with SourcePackage %s %v=%s", pkg.Path(), want.name, want.typ, want.value, want.name, t, c.Val())
}

// Keep the paths resolved by XGo, including shorthand and relative imports.
// Both named and implicit imports define a package name.
type importRecorder []string

func (r *importRecorder) Def(_ *xast.Ident, obj types.Object) {
	if name, ok := obj.(*types.PkgName); ok {
		*r = append(*r, name.Imported().Path())
	}
}
func (r *importRecorder) Implicit(_ xast.Node, obj types.Object)    { r.Def(nil, obj) }
func (*importRecorder) Type(xast.Expr, types.TypeAndValue)          {}
func (*importRecorder) Instantiate(*xast.Ident, types.Instance)     {}
func (*importRecorder) Use(*xast.Ident, types.Object)               {}
func (*importRecorder) Select(*xast.SelectorExpr, *types.Selection) {}
func (*importRecorder) Scope(xast.Node, *types.Scope)               {}
