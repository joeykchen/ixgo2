package main

import (
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"
	"io"
	"os"
	"slices"

	"github.com/joeykchen/ixgo2/gen"
)

// Keep inferred state local to the generation run. Both Go and JSON use
// the same public schema, including all nested binding rules.
type manifest struct {
	gen.HostSpec
	callOnce   map[string]bool // proven synchronous native callbacks, keyed by qualified name
	instances  []instanceRule
	extension  *extensionPlan
	plans      map[string]*packagePlan
	skipped    *skipReport
	localCalls map[string][]string  // unresolved calls in each framework package
	assertions []interfaceAssertion // optional capabilities used by shared Go files
	classes    *classExport         // inferred from a project with a native work interface
	archive    string               // CLI-only name of an embedded XGo archive
	projects   map[string][]string  // project bases from gox.mod, grouped by framework package
	preset     []string             // packages provided by -xgolib
	omit       []string             // explicitly replaced XGo library packages
}

// Discovery can reorder binding groups. Keep inferred defaults by import
// path, independent of the groups that explicitly grant a symbol.
type packagePlan struct {
	extra     bool // whole package selected by a positional host argument
	unwrapPkg *types.Package
	unwrap    string
}

func (m *manifest) packagePlan(path string) *packagePlan {
	if m.plans == nil {
		m.plans = make(map[string]*packagePlan)
	}
	if m.plans[path] == nil {
		m.plans[path] = new(packagePlan)
	}
	return m.plans[path]
}

type packageBindings = gen.Package
type objectBinding = gen.Object
type objectStorage = gen.Storage
type attachField = gen.AttachField

func newManifest(pkg string, bindings ...packageBindings) manifest {
	return manifest{HostSpec: gen.HostSpec{Package: pkg, Bindings: bindings}}
}

func scriptType(obj objectBinding, name string) string {
	if obj.ScriptType != "" {
		return obj.ScriptType
	}
	return name
}

func objectSymbol(obj objectBinding, name, method string) string {
	if symbol := obj.Symbols[method]; symbol != "" {
		return symbol
	}
	return "Xgo" + name + method
}

func emptyGroup(g packageBindings) bool {
	return len(g.Names)+len(g.Literals)+len(g.Aliases)+len(g.Scalars)+len(g.Records)+
		len(g.Sources)+len(g.SourceFiles)+len(g.Adapters)+len(g.ProxyTypes)+len(g.Objects) == 0
}

func validPackageName(name string) bool {
	return name != "_" && token.IsIdentifier(name)
}

func readManifest(file string) (manifest, error) {
	var m manifest
	f, err := os.Open(file)
	if err != nil {
		return m, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&m.HostSpec); err != nil {
		return m, fmt.Errorf("%s: %w", file, err)
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return m, fmt.Errorf("%s: unexpected data after manifest", file)
	}
	if !validPackageName(m.Package) || len(m.Bindings) == 0 {
		return m, fmt.Errorf("%s: expected a target package and bindings", file)
	}
	for index, group := range m.Bindings {
		if group.Path == "" {
			return m, fmt.Errorf("%s: bindings[%d] is missing path", file, index)
		}
	}
	return m, nil
}

func (m manifest) importPaths(extra []string) []string {
	paths := append(slices.Clone(extra), m.Imports...)
	for _, group := range m.Bindings {
		paths = append(paths, group.Path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (m manifest) create(out string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m.HostSpec); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
