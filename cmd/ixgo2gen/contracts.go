package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Preserve the parts of the adapter that are not visible in Bindings.
type bindingContract struct {
	plain  bool     // native signature only, no generated adapter
	script string   // direct signature or script wrapper, including forward/unwrap
	native ast.Expr // local adapter initializer or a canonical shared call
}

var callbackNumber = regexp.MustCompile(`\b` + callbackPrefix + `[0-9]+\b`)

const contractDoc = "// BindingContracts returns per-symbol fingerprints of the generated adapters.\n"

// Keep the inlined frame as the contract for equivalent register adapters
// and shared factories. These frames only use a resolver and ixgo2 accessors.
func (g *generator) frameContract(key, frame string) error {
	if g.contracts == nil {
		return nil
	}
	expr, err := parser.ParseExpr(frame)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	normalizeImports(expr, map[string]string{"ixgo2": runtimePath})
	plan := g.contracts[key]
	plan.native = expr
	g.contracts[key] = plan
	return nil
}

func normalizeImports(root ast.Node, imports map[string]string) {
	for node := range ast.Preorder(root) {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if path := imports[selectorPackage(sel)]; path != "" {
				sel.X = &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(path)}
			}
		}
	}
}

// Hash only the generated code that implements this binding. Import aliases
// and helper numbers depend on other grants and must not enter the identity.
func (g *generator) writeContracts(src *bytes.Buffer, file *ast.File, entries map[string]ast.Expr) error {
	imports := make(map[string]string, len(g.imports))
	for alias, pkg := range g.imports {
		imports[alias] = pkg.Path()
	}
	normalizeImports(file, imports)
	// Callback, slice and value packer names are allocated in discovery order.
	// Resolve them to their implementations, including native conversions.
	helpers := make(map[*ast.Object]string)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Name.Obj != nil && strings.HasPrefix(fn.Name.Name, helperPrefix) {
			body := sha256.New()
			if err := format.Node(body, token.NewFileSet(), &ast.FuncLit{Type: fn.Type, Body: fn.Body}); err != nil {
				return err
			}
			helpers[fn.Name.Obj] = fmt.Sprintf("helper%x", body.Sum(nil))
		}
	}

	src.WriteString(contractDoc + "func BindingContracts() map[string]string { return map[string]string{\n")
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		plan := g.contracts[key]
		if plan.plain {
			continue
		}
		h := sha256.New()
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", g.provider, key, callbackNumber.ReplaceAllString(plan.script, callbackPrefix))
		expr := cmp.Or(plan.native, entries[key])
		for node := range ast.Preorder(expr) {
			id, ok := node.(*ast.Ident)
			if !ok {
				continue
			}
			if name := helpers[id.Obj]; name != "" {
				id.Name = name
			}
		}
		if err := format.Node(h, token.NewFileSet(), expr); err != nil {
			return err
		}
		fmt.Fprintf(src, "%q: \"v1:adapter:%x\",\n", key, h.Sum(nil))
	}
	src.WriteString("}}\n")
	if g.split() {
		g.frontend.wrappers.WriteString(contractDoc + "func BindingContracts() map[string]string {return ixgenRuntime.BindingContracts()}\n")
	}
	return nil
}
