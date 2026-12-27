package main

import (
	"fmt"
	"go/token"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/xgo"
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
func (g *generator) embedHost(archive string, l *xgo.ClassLifecycle, build sourcefs.Context, c *classExport) error {
	if module.CheckFilePath(archive) != nil || strings.ContainsAny(archive, "*?[]") || strings.HasPrefix(archive, "all:") {
		return fmt.Errorf("invalid host archive name %q", archive)
	}
	if l != nil && l.Factory != "" {
		if !validResolver(l.Factory) {
			return fmt.Errorf("lifecycle: invalid factory name %q", l.Factory)
		}
		g.reserved[l.Factory] = true
		g.reserved[l.Factory+"Entry"] = true
		g.factory = l.Factory
	}
	file := g.frontend
	file.imports["_"] = types.NewPackage("embed", "embed")
	host := file.importAlias(types.NewPackage(xgoPath, "xgo"))
	front := file.importAlias(types.NewPackage(modulePath+"/xgofront", "xgofront"))
	hook, err := lifecycleHook(l, host)
	if err != nil {
		return err
	}
	target := fmt.Sprintf("Target:%s.Target{GOOS:%q,GOARCH:%q}", front, build.GOOS, build.GOARCH)
	if len(build.BuildTags) != 0 {
		target += fmt.Sprintf(",BuildTags:%#v", build.BuildTags)
	}
	value := fmt.Sprintf(`%s.Host{Frontend:%s.Config{API:[]byte(ixgenArchive),Package:"main",%s},Bindings:Bindings()}%s`, host, front, target, hook)
	// Both hosts capture the original adapters before extensions can
	// replace them. Only the source host imports the runtime subpackage.
	factory := func(value, prefix string) string {
		if c == nil || len(c.exits) == 0 {
			return "return " + value
		}
		g.reserved["ScopedExits"] = true
		return "h := " + value + "\nh.Options.ScopedExits = " + prefix + "ScopedExits(h.Bindings)\nreturn h"
	}
	if c != nil && c.entry != "" {
		project := g.hostHelper("ProjectFile")
		fmt.Fprintf(&file.wrappers, `
// %[1]s identifies this project for implicit class imports.
const %[1]s = %[2]q

// %[3]s optionally restricts a builder to the declared project or a plain main.
func %[3]s(files map[string][]byte) error {
	return %[4]s.CheckEntry(files, %[5]q)
}

// %[6]s installs an extension under its declared package name.
func %[6]s(spec %[7]s.ExtensionSpec) %[7]s.Option {return spec.ForClass(%[1]s, "")}
`, project, c.entry, g.hostHelper("CheckEntry"), front, c.pattern, g.hostHelper("WithExtension"), host)
		if g.split() {
			fmt.Fprintf(&file.wrappers, `
// %[1]s selects the same extensions for compilation and publication.
func %[1]s(extensions ...%[2]s.ProjectExtension) (%[2]s.Option, []ixgo2.ExtensionSpec) {
	return %[2]s.ProjectExtensions(%[3]s,extensions...)
}
`, g.hostHelper("ProjectExtensions"), host, project)
		}
	}
	prefix := ""
	if g.factory == "" {
		g.wrappers.WriteString(`
// EntryPoints returns the generated launch set for this host.
func EntryPoints(*ixgo2.Program) []string { return []string{"main"} }
`)
	}
	if g.split() {
		prefix = "ixgenRuntime."
		syncName := g.importAlias(types.NewPackage("sync", "sync"))
		publisher := "NewHost()"
		if g.cacheBindings {
			publisher = "ixgenHost(ixgenBindings())"
			fmt.Fprintf(&g.wrappers, `
var ixgenTableOnce %s.Once
var ixgenCached ixgo2.Bindings

func ixgenBindings() ixgo2.Bindings {
 ixgenTableOnce.Do(func(){ ixgenCached = ixgenBuildBindings() })
 return ixgenCached
}

// Bindings returns an independent table of the generated host adapters.
func Bindings() ixgo2.Bindings {return ixgenBindings().Clone()}
`, syncName)
		}
		loader := fmt.Sprintf(`ixgo2.PublicationHost{Bindings:bindings, Target:%q,DefaultContract:ixgenContract,DefaultEntries:EntryPoints}`, build.GOOS+"/"+build.GOARCH)
		// Initializing sync.OnceValue at package scope would force source-only
		// programs to link the runtime contract table.
		fmt.Fprintf(&g.wrappers, `
var ixgenContractOnce, ixgenPublisherOnce %[1]s.Once
var ixgenContracts map[string]string
var ixgenPublisher ixgo2.Publisher

func ixgenContract(name string) string {return ixgenContractTable()[name]}
func ixgenContractTable() map[string]string {
    ixgenContractOnce.Do(func(){ ixgenContracts = ixgenBuildContracts() })
    return ixgenContracts
}

// BindingContracts returns an independent copy of the adapter fingerprints.
func BindingContracts() map[string]string {return %[5]s.Clone(ixgenContractTable())}

// NewHost returns an independent bytecode host for this script target.
// Inspect and Load use the generated launch set unless Entries is set.
func NewHost() ixgo2.PublicationHost {return ixgenHost(Bindings())}

func ixgenHost(bindings ixgo2.Bindings) ixgo2.PublicationHost {
 %[2]s
}

// %[3]s shares the immutable base host across images and releases.
// Each publisher borrows its own extension list until inspection or loading.
func %[3]s(extensions ...ixgo2.ExtensionSpec) ixgo2.Publisher {
	ixgenPublisherOnce.Do(func(){ ixgenPublisher = ixgo2.NewPublisher(%[4]s) })
	p := ixgenPublisher
	p.Extensions = extensions
	return p
}

// NewReleaseHost returns a publication host with its entry points installed.
// The generated bindings, contracts, target and scoped exits are shared with
// NewHost. Entries are copied so callers may reuse or change their slice.
func NewReleaseHost(entries ...string) ixgo2.PublicationHost {
	h := NewHost()
	h.Entries = append([]string(nil), entries...)
	return h
}
`, syncName, factory(loader, ""), g.hostHelper("NewPublisher"), publisher, g.importAlias(types.NewPackage("maps", "maps")))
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
	return &%[2]s.Builder[ixgo2.Execution]{NewHost: NewHost, Wrap:func(p *ixgo2.Program) ixgo2.Execution {return ixgo2.Execution{Code:p}}}
}

// MarshalBytecode retains the launch functions required by this host.
func MarshalBytecode(p *ixgo2.Program) ([]byte,error) {
	return ixgo2.MarshalEntryPoints(p,%[4]sEntryPoints(p)...)
}
`, archive, host, factory(value, prefix), prefix, g.hostHelper("NewBuilder"))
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
