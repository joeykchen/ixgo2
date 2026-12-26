package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A shared adapter factory and the same adapter inlined at its call site
// have one ABI. Record the plan before the generator chooses between them.
type bindingContract struct {
	script string
	frame  bool
}

func (g *generator) functionContract(key string, sig *types.Signature, frame bool) {
	if g.contracts == nil {
		return
	}
	typ, _ := plainSignature(sig, true)
	g.contracts[key] = bindingContract{script: typ, frame: frame}
}

var callbackNumber = regexp.MustCompile(`\b` + callbackPrefix + `[0-9]+\b`)

const contractDoc = "// BindingContracts returns per-symbol fingerprints of the generated adapters.\n"

// Hash only the generated code that implements this binding. Import aliases
// and helper numbers depend on other grants and must not enter the identity.
func (g *generator) writeContracts(src *bytes.Buffer) error {
	file, err := parser.ParseFile(token.NewFileSet(), "", src.Bytes(), 0)
	if err != nil {
		return err
	}
	entries := make(map[string]ast.Expr)
	for node := range ast.Preorder(file) {
		table, ok := node.(*ast.CompositeLit)
		if !ok || !ixgo2Selector(table.Type, "Bindings") {
			continue
		}
		for _, entry := range table.Elts {
			item := entry.(*ast.KeyValueExpr)
			if generatedCall(item.Value) {
				key, _ := strconv.Unquote(item.Key.(*ast.BasicLit).Value)
				entries[key] = item.Value
			}
		}
	}
	for node := range ast.Preorder(file) {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if pkg := g.imports[selectorPackage(sel)]; pkg != nil {
				sel.X = ast.NewIdent(strconv.Quote(pkg.Path()))
			}
		}
	}
	// Callback, slice and value packer names are allocated in discovery order.
	// Resolve them to their implementations, including native conversions.
	helpers := make(map[*ast.Object]string)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && strings.HasPrefix(fn.Name.Name, helperPrefix) {
			var body bytes.Buffer
			if err := format.Node(&body, token.NewFileSet(), &ast.FuncLit{Type: fn.Type, Body: fn.Body}); err != nil {
				return err
			}
			helpers[fn.Name.Obj] = fmt.Sprintf("helper%x", sha256.Sum256(body.Bytes()))
		}
	}

	src.WriteString(contractDoc + "func BindingContracts() map[string]string { return map[string]string{\n")
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		expr := entries[key]
		plan := g.contracts[key]
		h := sha256.New()
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", g.provider, key, callbackNumber.ReplaceAllString(plan.script, callbackPrefix))
		if plan.frame {
			fmt.Fprint(h, "frame")
		} else {
			for node := range ast.Preorder(expr) {
				if id, ok := node.(*ast.Ident); ok && helpers[id.Obj] != "" {
					id.Name = helpers[id.Obj]
				}
			}
			if err := format.Node(h, token.NewFileSet(), expr); err != nil {
				return err
			}
		}
		fmt.Fprintf(src, "%q: \"v1:adapter:%x\",\n", key, h.Sum(nil))
	}
	src.WriteString("}}\n")
	if g.split() {
		g.frontend.wrappers.WriteString(contractDoc + "func BindingContracts() map[string]string {return ixgenRuntime.BindingContracts()}\n")
	}
	return nil
}
