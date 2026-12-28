package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/format"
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
	native ast.Expr // local adapter initializer or a shared function signature
}

var callbackNumber = regexp.MustCompile(`\b` + callbackPrefix + `[0-9]+\b`)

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

	keys := slices.Sorted(maps.Keys(entries))
	keys = slices.DeleteFunc(keys, func(key string) bool { return g.contracts[key].plain })
	revisions := make([]uint64, len(keys))
	for i, key := range keys {
		plan := g.contracts[key]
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
		// Zero is reserved for an unversioned binding.
		revisions[i] = cmp.Or(binary.BigEndian.Uint64(h.Sum(nil)), uint64(1))
	}
	writeContractTable(src, keys, revisions)
	if g.split() {
		g.frontend.wrappers.WriteString(`
// BindingContract returns the adapter revision or zero for an unknown name.
func BindingContract(name string) uint64 { return ixgenRuntime.BindingContract(name) }

// BindingContracts visits adapter revisions in name order.
func BindingContracts(yield func(string, uint64) bool) { ixgenRuntime.BindingContracts(yield) }
`)
	}
	return nil
}

func writeContractTable(src *bytes.Buffer, keys []string, revisions []uint64) {
	src.WriteString("var ixgenContracts = [...]struct {name string; revision uint64}{\n")
	for i, name := range keys {
		fmt.Fprintf(src, "{%q,0x%016x},", name, revisions[i])
		if i%3 == 2 {
			src.WriteByte('\n')
		}
	}
	src.WriteString(`
}

// BindingContract returns the adapter revision or zero for an unknown name.
func BindingContract(name string) uint64 {
    lo, hi := 0, len(ixgenContracts)
    for lo < hi {
        mid := int(uint(lo+hi) >> 1)
        if ixgenContracts[mid].name < name { lo = mid + 1 } else { hi = mid }
    }
    if lo < len(ixgenContracts) && ixgenContracts[lo].name == name {
        return ixgenContracts[lo].revision
    }
    return 0
}

// BindingContracts visits adapter revisions in name order.
func BindingContracts(yield func(string, uint64) bool) {
    for _, c := range ixgenContracts[:] {
        if !yield(c.name, c.revision) { return }
    }
}
`)
}
