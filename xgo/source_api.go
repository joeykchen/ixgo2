package xgo

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/goplus/gogen"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Validate the public subset of the final scope, including any native
// bindings and patches. XGo adds synthetic overloads to imported packages.
func checkSourceAPI(impl, api *types.Package) error {
	if api == nil {
		return nil
	}
	for _, name := range api.Scope().Names() {
		want := api.Scope().Lookup(name)
		if !isDeclaration(want) {
			continue
		}
		got := impl.Scope().Lookup(name)
		if x, ok := want.(*types.Const); ok {
			if y, ok := got.(*types.Const); ok && (x.Val().Kind() != y.Val().Kind() || !constant.Compare(x.Val(), token.EQL, y.Val())) {
				return fmt.Errorf("import %q: declaration %s=%s conflicts with SourcePackage %s=%s", impl.Path(), name, x.Val(), name, y.Val())
			}
		}
		if reflect.TypeOf(want) != reflect.TypeOf(got) || !matchesDeclaration(want, got) {
			return fmt.Errorf("import %q: declaration %v conflicts with SourcePackage %v", impl.Path(), want, got)
		}
	}
	return nil
}

func isDeclaration(obj types.Object) bool {
	if f, ok := obj.(*types.Func); ok {
		if _, synthetic := gogen.CheckFuncEx(f.Signature()); synthetic {
			return false
		}
	}
	return obj.Exported()
}

func matchesDeclaration(want, got types.Object) bool {
	x, y := want.Type(), got.Type()
	if o, ok := want.(*types.TypeName); ok {
		if o.IsAlias() != got.(*types.TypeName).IsAlias() {
			return false
		}
		if o.IsAlias() {
			x, y = types.Unalias(x), types.Unalias(y)
		} else if n, ok := x.(*types.Named); ok {
			for method := range n.Methods() {
				if !isDeclaration(method) {
					continue
				}
				_, pointer := method.Signature().Recv().Type().(*types.Pointer)
				other, _, _ := types.LookupFieldOrMethod(y, pointer, nil, method.Name())
				if f, ok := other.(*types.Func); !ok || !matchesDeclaration(method, f) {
					return false
				}
			}
			x, y = x.Underlying(), y.Underlying()
		}
	}
	// Separate checks give local names distinct identities. Resolve the
	// declaration's local names in the implementation's package scope.
	if types.IdenticalIgnoreTags(x, y) || types.TypeString(x, nil) == types.TypeString(y, nil) {
		return true
	}
	expr := types.TypeString(x, types.RelativeTo(want.Pkg()))
	t, err := types.Eval(token.NewFileSet(), got.Pkg(), token.NoPos, expr)
	return err == nil && types.IdenticalIgnoreTags(t.Type, y)
}

// Report a stable filename without exposing host source in diagnostics.
func differingFile(a, b map[string]string) string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(names)
	for _, name := range names {
		x, left := a[name]
		y, right := b[name]
		if left != right || x != y {
			return name
		}
	}
	return ""
}

// A folded array bound can remove the last selector and its import. Link
// explicitly bound implementations even then, without editing a reusable AST.
func (h Host) linkFiles(src *xgofront.Source) []*ast.File {
	files := src.Files()
	var extra []*ast.ImportSpec
	for _, name := range src.ConstantImports {
		if _, ok := h.Bindings[name].(ixgo2.SourcePackage); !ok {
			continue
		}
		if slices.ContainsFunc(src.File.Imports, func(imp *ast.ImportSpec) bool {
			path, _ := strconv.Unquote(imp.Path.Value)
			return path == name
		}) {
			continue
		}
		extra = append(extra, &ast.ImportSpec{Name: ast.NewIdent("_"), Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(name)}})
	}
	if len(extra) != 0 {
		file := *src.File
		decl := &ast.GenDecl{Tok: token.IMPORT}
		for _, imp := range extra {
			decl.Specs = append(decl.Specs, imp)
		}
		file.Imports = slices.Concat(extra, file.Imports)
		file.Decls = append([]ast.Decl{decl}, file.Decls...)
		files[len(files)-1] = &file
	}
	return files
}
