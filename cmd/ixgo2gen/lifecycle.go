package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/xgo"
)

// Validate at generation time. Emit a typed literal so the target needs
// neither the manifest nor a JSON decoder at startup.
func lifecycleHook(l *xgo.ClassLifecycle, alias string) (string, error) {
	if l == nil {
		return "", nil
	}
	if l.Register == "" {
		return "", fmt.Errorf("lifecycle requires register")
	}
	refs := []string{l.New, l.Register, l.Lookup, l.Group, l.Launch}
	if l.Fields != nil {
		refs = append(refs, l.Fields.Scalar)
	}
	for _, ref := range refs {
		if ref != "" && !validScriptFunc(ref) {
			return "", fmt.Errorf("lifecycle: invalid function name %q", ref)
		}
	}
	var hook strings.Builder
	fmt.Fprintf(&hook, ".WithLifecycle(%s.ClassLifecycle{\n", alias)
	write := func(key, val string) {
		if val != "" {
			fmt.Fprintf(&hook, "%s:%q,\n", key, val)
		}
	}
	write("Setup", l.Setup)
	write("New", l.New)
	write("Lookup", l.Lookup)
	write("Group", l.Group)
	write("Register", l.Register)
	write("Attach", l.Attach)
	write("ProjectMain", l.ProjectMain)
	write("Factory", l.Factory)
	write("Launch", l.Launch)
	write("Native", l.Native)
	write("CloneFlag", l.CloneFlag)
	if l.WorkArgs {
		hook.WriteString("WorkArgs:true,\n")
	}
	if fields := l.Fields; fields != nil {
		fmt.Fprintf(&hook, "Fields:&%s.ClassFields{\n", alias)
		write("Scalar", fields.Scalar)
		if len(fields.Named) > 0 {
			fmt.Fprintf(&hook, "Named:map[string]%s.ClassField{\n", alias)
			for _, name := range slices.Sorted(maps.Keys(fields.Named)) {
				rule := fields.Named[name]
				fmt.Fprintf(&hook, "%q:{Pointer:%q,Clone:%q},\n", name, rule.Pointer, rule.Clone)
			}
			hook.WriteString("},\n")
		}
		hook.WriteString("},\n")
	}
	hook.WriteString("})")
	return hook.String(), nil
}

// An inferred class package gives the factory a concrete return type.
// Manually supplied protocols retain their opaque handle.
func (g *generator) emitFactory(c *classExport) {
	if g.factory == "" {
		return
	}
	typ, result := "any", "return result.Interface(), nil"
	if c != nil {
		typ = "*" + c.importAlias(g) + "." + c.root
		errors := g.importAlias(types.NewPackage("errors", "errors"))
		result = fmt.Sprintf(`project, ok := result.Interface().(%s)
 if !ok || project == nil {return nil, %s.New(%q)}
 return project, nil`, typ, errors, "xgo: factory "+g.factory+" did not return "+typ)
	}
	setup := ""
	install := ""
	if c != nil && c.prefix != "" {
		classPkg := c.importAlias(g)
		name := g.hostHelper("installClassRuntime")
		install = fmt.Sprintf(`
func %s(i *ixgo2.Instance) {
	if _, err := i.InstallClassFactory(%s.ClassModelFactory()); err != nil {
		panic(err)
	}
}
`, name, classPkg)
		setup = fmt.Sprintf("setup = append([]func(*ixgo2.Instance){%s}, setup...)", name)
	}
	// Inlining the adapter across packages loses the generic callee's
	// escape summary in Go 1.26. Keep setup functions on the caller's stack.
	fmt.Fprintf(&g.wrappers, `
// %[1]sEntry names the constructor to retain in a published program.
const %[1]sEntry = %[1]q

// %[1]s creates a project in an initialized instance without launching it.
func %[1]s(i *ixgo2.Instance) (%[2]s,error) {
 result,err:=i.CallOnce(%[1]sEntry)
 if err!=nil{return nil,err}
 %[3]s
}

// %[4]s initializes a fresh project without calling main.
//go:noinline
func %[4]s(e ixgo2.Execution,setup ...func(*ixgo2.Instance)) (%[2]s,error) {
 %[5]s
 return ixgo2.Instantiate(e,%[1]sEntry,%[1]s,setup...)
}

// EntryPoints returns the generated launch set for this host.
func EntryPoints(p *ixgo2.Program) []string {
 if p.HasFunction(%[1]sEntry) { return []string{"main", %[1]sEntry} }
 return []string{"main"}
}
`, g.factory, typ, result, g.hostHelper("Instantiate"), setup)
	if install != "" {
		// Keep the generated setup hook adjacent to the factory. It runs before
		// user hooks and package initialization, so class-aware host functions
		// can construct the native root through the VM runtime.
		g.wrappers.WriteString(install)
	}
}

// XGo supplies the initialized work instances as root fields or arguments.
func (g *generator) emitLifecycleEntry(pkg *types.Package, base string, l *xgo.ClassLifecycle) error {
	name := "XGot_" + base + "_Main"
	fn, ok := pkg.Scope().Lookup(name).(*types.Func)
	if !ok {
		return fmt.Errorf("lifecycle: missing %s.%s", pkg.Path(), name)
	}
	sig := fn.Signature()
	want := 1
	if sig.Variadic() {
		want++
	}
	if sig.Results().Len() != 0 || sig.TypeParams().Len() != 0 || sig.Params().Len() != want {
		return fmt.Errorf("lifecycle: expected %s.%s to take a project and optional variadic work classes", pkg.Path(), name)
	}
	stub, err := g.sourcePackage(pkg)
	if err != nil {
		return err
	}
	entry, err := l.EntrySource(base)
	if err != nil {
		return fmt.Errorf("lifecycle: %w", err)
	}
	stub.decls[name] = token.FUNC
	fmt.Fprint(stub, "\n", entry)
	return nil
}
