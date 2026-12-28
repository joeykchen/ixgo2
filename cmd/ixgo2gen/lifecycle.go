package main

import (
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strings"
)

// Both declarations share the host package with handwritten adapters.
func (c *classExport) factoryNames() []string {
	if c == nil {
		return nil
	}
	return []string{c.lifecycle.Factory, c.lifecycle.Factory + "Entry"}
}

// Emit the inferred protocol as a typed literal.
func (c *classExport) lifecycleHook(alias string) string {
	if c == nil {
		return ""
	}
	l := c.lifecycle
	var hook strings.Builder
	fmt.Fprintf(&hook, ".WithLifecycle(%s.ClassLifecycle{\n", alias)
	fmt.Fprintf(&hook, "Factory:%q,\nLaunch:%q,\n", l.Factory, l.Launch)
	if l.CloneFlag != "" {
		fmt.Fprintf(&hook, "CloneFlag:%q,\n", l.CloneFlag)
	}
	if l.WorkArgs {
		hook.WriteString("WorkArgs:true,\n")
	}
	if fields := l.Fields; fields != nil {
		fmt.Fprintf(&hook, "Fields:&%s.ClassFields{\n", alias)
		if fields.SkipScalars {
			hook.WriteString("SkipScalars:true,\n")
		}
		if fields.SkipGroups {
			hook.WriteString("SkipGroups:true,\n")
		}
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
	return hook.String()
}

// An inferred class package gives the factory a concrete return type.
func (g *generator) emitFactory(c *classExport) {
	if c == nil {
		return
	}
	typ := "*" + c.importAlias(g) + "." + c.root
	errors := g.importAlias(types.NewPackage("errors", "errors"))
	result := fmt.Sprintf(`project, ok := result.Interface().(%s)
 if !ok || project == nil {return nil, %s.New(%q)}
 return project, nil`, typ, errors, "xgo: factory "+c.lifecycle.Factory+" did not return "+typ)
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
 return ixgo2.Instantiate(e,%[1]sEntry,%[1]s,setup...)
}

// EntryPoints returns the generated launch set for this host.
func EntryPoints(p *ixgo2.Program) []string {
 if p.HasFunction(%[1]sEntry) { return []string{"main", %[1]sEntry} }
 return []string{"main"}
}
`, c.lifecycle.Factory, typ, result, g.hostHelper("Instantiate"))
}
