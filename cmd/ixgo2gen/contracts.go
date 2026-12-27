package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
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

	keys := slices.Sorted(maps.Keys(entries))
	keys = slices.DeleteFunc(keys, func(key string) bool { return g.contracts[key].plain })
	revisions := make([]string, len(keys))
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
		revisions[i] = fmt.Sprintf("%s%016x", contractPrefix, binary.BigEndian.Uint64(h.Sum(nil)))
	}
	writeContractTable(src, keys, revisions, g.split() && g.extension == nil)
	if g.split() {
		g.frontend.wrappers.WriteString(contractDoc + "func BindingContracts() map[string]string {return ixgenRuntime.BindingContracts()}\n")
	}
	return nil
}

const contractPrefix = "v2:adapter:"
const contractHexWidth = 16

func writeContractTable(src *bytes.Buffer, keys, revisions []string, cached bool) {
	if !cached {
		src.WriteString(contractDoc + "func BindingContracts() map[string]string {return map[string]string{\n")
		for i, key := range keys {
			fmt.Fprintf(src, "%q: %q,\n", key, revisions[i])
		}
		src.WriteString("}}\n")
		return
	}
	// Keep the key literals shared with Bindings and store fingerprints as
	// integers. The tiny formatter avoids a second string table or imports.
	src.WriteString("func ixgenContractFingerprint(id uint64) string {\nconst digits=\"0123456789abcdef\"\nconst prefix=\"v2:adapter:\"\nvar out [len(prefix)+16]byte\ncopy(out[:],prefix)\n")
	for i := range 16 {
		fmt.Fprintf(src, "out[%d]=digits[(id>>%d)&15]\n", len(contractPrefix)+i, 60-4*i)
	}
	src.WriteString("return string(out[:])\n}\n")
	src.WriteString("func ixgenBuildContracts() map[string]string {\nnames:= [...]string{\n")
	for group := range slices.Chunk(keys, 3) {
		for _, key := range group {
			fmt.Fprintf(src, "%q,", key)
		}
		src.WriteByte('\n')
	}
	src.WriteString("}\nrevisions:= [...]uint64{\n")
	for group := range slices.Chunk(revisions, 3) {
		for _, revision := range group {
			id, err := strconv.ParseUint(strings.TrimPrefix(revision, contractPrefix), 16, 64)
			if err != nil {
				panic(fmt.Sprintf("invalid contract fingerprint %q: %v", revision, err))
			}
			fmt.Fprintf(src, "0x%016x,", id)
		}
		src.WriteByte('\n')
	}
	src.WriteString(`}
    table:=make(map[string]string,len(names))
    for i,name:=range names[:] {table[name]=ixgenContractFingerprint(revisions[i])}
    return table
}
`)
}
