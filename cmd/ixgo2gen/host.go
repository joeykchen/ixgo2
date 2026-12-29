package main

import (
	"fmt"
	"go/token"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"golang.org/x/mod/module"
)

// New convenience functions must not invalidate an existing resolver or
// factory. Reserve the final spelling before importing any host packages.
func (g *generator) hostHelper(name string) string {
	for g.reserved[name] || g.imports[name] != nil || g.frontend.imports[name] != nil {
		name += "_"
	}
	g.reserved[name] = true
	return name
}

// Embed immutable data. Host configurations own both their bindings and
// their archive bytes, so extensions can edit either without affecting peers.
func (g *generator) embedHost(archive string, build sourcefs.Context, c *classExport) error {
	if module.CheckFilePath(archive) != nil || strings.ContainsAny(archive, "*?[]") || strings.HasPrefix(archive, "all:") {
		return fmt.Errorf("invalid host archive name %q", archive)
	}
	for _, name := range c.factoryNames() {
		g.reserved[name] = true
	}
	file := g.frontend
	file.importInit("embed")
	host := file.importAlias(types.NewPackage(xgoPath, "xgo"))
	front := file.importAlias(types.NewPackage(modulePath+"/xgofront", "xgofront"))
	hook := c.lifecycleHook(host)
	target := fmt.Sprintf("Target:%s.Target{GOOS:%q,GOARCH:%q}", front, build.GOOS, build.GOARCH)
	if len(build.BuildTags) != 0 {
		target += fmt.Sprintf(",BuildTags:%#v", build.BuildTags)
	}
	config := fmt.Sprintf(`%s.Config{API:[]byte(ixgenArchive),Package:"main",%s}`, front, target)
	if c != nil && len(c.projectHooks)+len(c.workHooks) != 0 {
		config += fmt.Sprintf(".WithClassHooks(%q,%q,%#v,%#v)", c.path, c.root, c.projectHooks, c.workHooks)
	}
	value := fmt.Sprintf(`%s.Host{Frontend:%s,Bindings:Bindings()}%s`, host, config, hook)
	// Both hosts capture the original adapters before extensions can
	// replace them. Only the source host imports the runtime subpackage.
	factory := func(value, prefix string) string {
		if c == nil || len(c.exits) == 0 {
			return "return " + value
		}
		g.reserved["ScopedExits"] = true
		return "h := " + value + "\nh.Options.ScopedExits = " + prefix + "ScopedExits(h.Bindings)\nreturn h"
	}
	project, check := `""`, ""
	if c != nil && c.entryFile != "" {
		project = g.hostHelper("ProjectFile")
		entry := g.hostHelper("CheckEntry")
		check = "Check:" + entry + ","
		fmt.Fprintf(&file.wrappers, `
// %[1]s identifies this project for implicit class imports.
const %[1]s = %[2]q

// %[3]s restricts the default builder to the declared project or a plain main.
func %[3]s(files map[string][]byte) error {
	return %[4]s.CheckEntry(files, %[5]q)
}
`, project, c.entryFile, entry, front, c.pattern)
	}
	fmt.Fprintf(&file.wrappers, `
// %[1]s installs packages and their optional project imports atomically.
func %[1]s(specs ...%[2]s.ExtensionSpec) %[2]s.Option {
    return %[2]s.WithExtensions(%[3]s,specs...)
}
`, g.hostHelper("WithExtensions"), host, project)
	if g.split() {
		fmt.Fprintf(&file.wrappers, `
// %[1]s selects the same extensions for compilation and publication.
func %[1]s(extensions ...%[2]s.ProjectExtension) ([]%[2]s.Option, []ixgo2.ExtensionSpec, error) {
    return %[2]s.ProjectExtensions(%[3]s,extensions...)
}
`, g.hostHelper("ProjectExtensions"), host, project)
	}
	prefix := ""
	if c == nil {
		g.wrappers.WriteString(`
// EntryPoints returns the generated launch set for this host.
func EntryPoints(*ixgo2.Program) []string { return []string{"main"} }
`)
	}
	if g.split() {
		if g.image.Hosts == nil || g.image.ExactConstants {
			g.importInit(runtimePath + "/exactconst")
		}
		if g.image.Hosts == nil || g.image.ScriptReflection {
			g.importInit(runtimePath + "/scriptreflect")
		}
		prefix = "ixgenRuntime."
		options := "ixgo2.LoadOptions{}"
		scoped := c != nil && len(c.exits) != 0
		if scoped {
			options = "ixgo2.LoadOptions{ScopedExits: ScopedExits(bindings)}"
		}
		// Custom base factories and adapter variables may change on each
		// call. Cache only tables that the generator owns in full.
		shared := "ixgo2.SharedHost(" + options + ", bindings)"
		table, syncName := "Bindings()", ""
		if g.cacheBindings {
			table = "ixgenBindings()"
			syncName = g.importAlias(types.NewPackage("sync", "sync"))
			fmt.Fprintf(&g.wrappers, `
var ixgenBindings = %s.OnceValue(ixgenBuildBindings)

// Bindings returns an independent table of the generated host adapters.
func Bindings() ixgo2.Bindings {return ixgenBindings().Clone()}
`, syncName)
		}
		setup := "bindings := " + table + "\nh := " + shared
		// Only players with scoped exits need additional cached state.
		// A source preview derives its own rules after installing declarations.
		if g.cacheBindings && scoped {
			fmt.Fprintf(&g.wrappers, `
var ixgenPlayerOnce %s.Once
var ixgenPlayer ixgo2.Host
`, syncName)
			setup = "ixgenPlayerOnce.Do(func(){bindings := ixgenBindings(); ixgenPlayer = " + shared + "})\nh := ixgenPlayer"
		}
		// Install the manifest callbacks only here. Source-only previews can
		// use Bindings without retaining the runtime contract table.
		fmt.Fprintf(&g.wrappers, `
// NewHost returns a player for this target with its own extension list.
// Inspect and Load derive the launch set unless Entries is set.
func NewHost(extensions ...ixgo2.ExtensionSpec) ixgo2.Host {
    %s
    h.Target = %q
    h.DefaultContract = BindingContract
    h.DefaultEntries = EntryPoints
    h.Extensions=append([]ixgo2.ExtensionSpec(nil),extensions...)
    return h
}
`, setup, build.GOOS+"/"+build.GOARCH)
	}
	fmt.Fprintf(&file.wrappers, `
//go:embed %q
var ixgenArchive string

// NewHost returns the generated bindings and XGo project declarations.
func NewHost() %[2]s.Host {
 %[3]s
}

// %[5]s compiles scripts into reusable executions with optional per-run hooks.
func %[5]s() *%[2]s.Builder[ixgo2.Execution] {
	return %[6]s(func(p *ixgo2.Program) ixgo2.Execution {return ixgo2.Execution{Code:p}})
}

// %[6]s keeps the host's project rules and adapts each compiled program.
func %[6]s[T any](wrap func(*ixgo2.Program) T) *%[2]s.Builder[T] {
	return &%[2]s.Builder[T]{NewHost: NewHost, %[7]s Wrap: wrap}
}

// MarshalBytecode retains the launch functions required by this host.
func MarshalBytecode(p *ixgo2.Program) ([]byte,error) {
	return ixgo2.MarshalEntryPoints(p,%[4]sEntryPoints(p)...)
}
`, archive, host, factory(value, prefix), prefix, g.hostHelper("NewBuilder"), g.hostHelper("NewBuilderFor"), check)
	return nil
}

// Only the standard single-method XGo entry contract is implicit. Frameworks
// requiring an owner, extra parameters or a different lifecycle supply sources.
func entryClass(obj types.Object) string {
	fn, ok := obj.(*types.Func)
	if !ok || !strings.HasPrefix(fn.Name(), "XGot_") || !strings.HasSuffix(fn.Name(), "_Main") {
		return ""
	}
	sig := fn.Signature()
	if sig.Params().Len() != 1 || sig.Results().Len() != 0 || sig.TypeParams().Len() != 0 {
		return ""
	}
	iface, ok := sig.Params().At(0).Type().Underlying().(*types.Interface)
	if !ok || !iface.IsMethodSet() || iface.NumMethods() != 1 {
		return ""
	}
	m := iface.Method(0)
	if m.Name() != "MainEntry" || m.Signature().Params().Len() != 0 || m.Signature().Results().Len() != 0 {
		return ""
	}
	class := strings.TrimSuffix(strings.TrimPrefix(fn.Name(), "XGot_"), "_Main")
	root, ok := fn.Pkg().Scope().Lookup(class).(*types.TypeName)
	if !ok || !root.Exported() {
		return ""
	}
	if _, ok := root.Type().Underlying().(*types.Struct); !ok {
		return ""
	}
	return class
}

func (g *generator) emitEntry(obj types.Object, class string) error {
	pkg, name := obj.Pkg(), obj.Name()
	stub, err := g.sourcePackage(pkg)
	if err != nil {
		return err
	}
	if stub.decls[name] == token.FUNC {
		return fmt.Errorf("%s already declared in script sources", name)
	}
	// A project using only package functions still embeds its root type.
	if key := pkg.Path() + "." + class; !g.seen[key] && !stub.hasType(class) {
		g.seen[key] = true
		fmt.Fprintf(stub, "\ntype %s struct{}\n", class)
	}
	if !g.seen["entry"] {
		g.seen["entry"] = true
		g.wrappers.WriteString(`
type ixgenEntry ixgo2.HostCallback
func (run ixgenEntry) MainEntry() {run()}
`)
	}
	sym := "Xgo" + name
	key, err := g.claimGenerated(pkg, sym)
	if err != nil {
		return err
	}
	fmt.Fprintf(stub, "\nfunc %s(root interface{MainEntry()}){%s(root.MainEntry)}\n", name, sym)
	fmt.Fprintf(&g.calls, "%q:ixgo2.HostFunc[func(func())](func(f ixgo2.CallFrame){%s.%s(ixgenEntry(f.Callback(0)))}),\n", key, g.importAlias(pkg), name)
	return nil
}
