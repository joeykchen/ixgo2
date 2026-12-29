// Package xgo compiles XGo scripts and class packages for the Go interpreter.
// It owns no runtime state. The resulting programs are ordinary ixgo2 programs.
package xgo

import (
	"fmt"
	"go/types"
	"io/fs"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/typecheck"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo/dynamic"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Host describes the script environment. Its zero value accepts plain XGo.
// Compile and CompileFS derive unqualified function declarations from Bindings.
// Treat the supplied maps as read-only while compiling.
type Host struct {
	Bindings ixgo2.Bindings
	Frontend xgofront.Config
	Options  compiler.Options
	// OnSource may inspect or instrument each lowered tree after class
	// discovery and before host declarations. Class discovery supplies the
	// original tree's type information. Otherwise info is nil. Both arguments
	// are borrowed for the duration of the hook. An error aborts compilation.
	OnSource func(src *xgofront.Source, info *types.Info) error
	classes  *classHost
}

// NewHost derives independent Go and XGo build inputs from a runtime host.
func NewHost(host ixgo2.Host) (Host, error) {
	opt, b, err := compiler.FromHost(host)
	return Host{Options: opt, Bindings: b}, err
}

// Clone copies the mutable inputs an extension can edit, including source
// packages, patches and the API archive. Class hosts share their type cache.
// Native values, type signatures, file systems and callbacks remain shared.
func (h Host) Clone() Host {
	h.Bindings = h.Bindings.Clone()
	h.Frontend = h.Frontend.Clone()
	h.Options = h.Options.Clone()
	return h
}

// File discovery and editor snapshots need the same selection as Compile
// but do not need to derive Go signatures for the whole binding table.
func (h Host) baseConfig() (xgofront.Config, error) {
	c := h.Frontend
	target, err := h.resolveTarget(compiler.Target{})
	if err != nil {
		return xgofront.Config{}, err
	}
	c.Target = target
	c.UseModuleVersion = c.UseModuleVersion || h.Options.UseModuleVersion
	c.BuildTags = slices.Concat(c.BuildTags, h.Options.BuildTags)
	return c, nil
}

// FrontendConfig merges bindings and build tags for Compile and CompileFS.
// The result owns its Builtins and BuildTags. Other fields are borrowed.
func (h Host) FrontendConfig() (xgofront.Config, error) {
	c, err := h.baseConfig()
	if err != nil {
		return xgofront.Config{}, err
	}
	if len(h.Bindings) != 0 || len(h.Options.Patches) != 0 {
		c.GoSources = h.sourceLoader(c.GoSources)
	}
	funcs, err := compiler.FuncSignatures(h.Bindings)
	if err != nil {
		return xgofront.Config{}, err
	}
	if len(funcs) == 0 {
		c.Builtins = maps.Clone(c.Builtins)
		return c, nil
	}
	for name, sig := range c.Builtins {
		if got, ok := funcs[name]; ok && (sig == nil || !types.Identical(got, sig)) {
			return xgofront.Config{}, fmt.Errorf("xgo: binding %q conflicts with its declaration", name)
		}
		funcs[name] = sig
	}
	c.Builtins = funcs
	return c, nil
}

func (h Host) sourceLoader(fallback func(string) (map[string]string, map[string]string)) func(string) (map[string]string, map[string]string) {
	bindings, patches := h.Bindings, h.Options.Patches
	return func(path string) (files map[string]string, patch map[string]string) {
		if src, ok := bindings[path].(ixgo2.SourcePackage); ok {
			// A nil binding is still explicit. GoSources reserves nil for fallback.
			if src == nil {
				src = ixgo2.SourcePackage{}
			}
			return map[string]string(src), patches[path]
		}
		if fallback != nil {
			files, patch = fallback(path)
		}
		if p, ok := patches[path]; ok {
			patch = p
		}
		return files, patch
	}
}

// ReadFiles reads entry files using the target, tags and classes used by Compile.
func (h Host) ReadFiles(dir fs.FS) (map[string][]byte, error) {
	c, err := h.baseConfig()
	if err != nil {
		return nil, err
	}
	return c.ReadFiles(dir)
}

// SourceMatcher snapshots the entry files selected by Compile. Rebuild the
// matcher when the host configuration or any dependency changes. With a
// custom LookupClass, serialize calls. A lookup panic invalidates the match.
func (h Host) SourceMatcher(files map[string][]byte) (func(map[string][]byte) bool, error) {
	c, err := h.baseConfig()
	if err != nil {
		return nil, err
	}
	return c.SourceMatcher(files)
}

// Run executes one XGo script as main.xgo. The script may call Go functions
// by name from bindings. Pass nil for a script without host bindings.
// Use [Host.Run] to select filenames, classes or other compiler settings.
func Run(source string, bindings ixgo2.Bindings) (int, error) {
	return runMain(Compile(source, bindings))
}

// Compile builds one XGo script as main.xgo for repeated execution.
// Use [Host.Compile] for multiple files or a configured framework.
func Compile(source string, bindings ixgo2.Bindings) (*ixgo2.Program, error) {
	return (Host{Bindings: bindings}).Compile(map[string][]byte{"main.xgo": []byte(source)})
}

// Run compiles an in-memory package and runs its initializers and main once.
// Use Compile to reuse code or to customize each instance.
func (h Host) Run(files map[string][]byte) (int, error) {
	return runMain(h.Compile(files))
}

// RunFS compiles and runs the root package, including local module imports.
func (h Host) RunFS(root fs.FS) (int, error) {
	return runMain(h.CompileFS(root))
}

func runMain(p *ixgo2.Program, err error) (int, error) {
	if err != nil {
		return 2, err
	}
	return p.RunMain()
}

// Compile lowers one in-memory package and its reachable source imports.
func (h Host) Compile(files map[string][]byte) (*ixgo2.Program, error) {
	p, _, err := h.compile(files, false)
	return p, err
}

// CompileSnapshot compiles an in-memory package and returns a matcher for
// the exact entry sources used by this build. Asset-only edits still match.
// Changes to host configuration or dependencies require another compilation.
// Serialize edits when using a custom LookupClass.
func (h Host) CompileSnapshot(files map[string][]byte) (*ixgo2.Program, func(map[string][]byte) bool, error) {
	h.Frontend.TrackSources = true
	return h.compile(files, false)
}

// CompileProject compiles a class project using WithLifecycle and returns
// its host-side description. The plan is also attached to the program and is
// preserved when the class-aware program is published as bytecode.
func (h Host) CompileProject(files map[string][]byte) (*ixgo2.Program, dynamic.ClassPlan, error) {
	if h.classes == nil {
		return nil, dynamic.ClassPlan{}, fmt.Errorf("xgo: CompileProject requires WithLifecycle")
	}
	p, _, err := h.compile(files, true)
	if err != nil {
		return nil, dynamic.ClassPlan{}, err
	}
	return p, *p.Classes(), nil
}

func (h Host) compile(files map[string][]byte, requireProject bool) (*ixgo2.Program, func(map[string][]byte) bool, error) {
	c, err := h.FrontendConfig()
	if err != nil {
		return nil, nil, err
	}

	var prepared *xgofront.Source
	var match func(map[string][]byte) bool
	var plan *dynamic.ClassPlan
	prepare := func(src *xgofront.Source) error {
		prepared, match = src, src.Matches
		var err error
		plan, err = h.prepareSource(src)
		if err != nil {
			return err
		}
		if requireProject && plan == nil {
			return fmt.Errorf("xgo: expected a class project")
		}
		if h.classes != nil {
			return h.classes.detach(src, c.Declarations)
		}
		return nil
	}
	if h.classes != nil {
		err = h.classes.cache.WithAST(c, files, prepare)
	} else {
		prepared, err = c.AST(files)
		if err == nil {
			err = prepare(prepared)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	p, err := h.compilePrepared(prepared, c.Target, plan)
	if err != nil {
		return nil, nil, err
	}
	return p, match, nil
}

// CompileFS compiles the root package, resolving local imports if go.mod exists.
func (h Host) CompileFS(root fs.FS) (*ixgo2.Program, error) {
	c, err := h.FrontendConfig()
	if err != nil {
		return nil, err
	}
	if h.Options.Assets == nil {
		h.Options.Assets = root
	}
	src, err := c.ASTFS(root)
	if err != nil {
		return nil, err
	}
	return h.CompileAST(src)
}

// CompileAST links a lowered tree. Explicit frontend and compiler targets
// must match its target. Conflicting sources or patches cannot
// replace constants already folded into the tree. Class linking edits the
// tree in place and requires a fresh tree for each compilation.
func (h Host) CompileAST(src *xgofront.Source) (*ixgo2.Program, error) {
	if src == nil {
		return nil, fmt.Errorf("xgo: missing source")
	}
	target, err := h.resolveTarget(src.Target)
	if err != nil {
		return nil, err
	}
	plan, err := h.prepareSource(src)
	if err != nil {
		return nil, err
	}
	return h.compilePrepared(src, target, plan)
}

func (h Host) compilePrepared(src *xgofront.Source, target compiler.Target, plan *dynamic.ClassPlan) (*ixgo2.Program, error) {
	opt, err := h.preparedOptions(src, target)
	if err != nil {
		return nil, err
	}
	if plan != nil {
		opt.Classes = plan
	}
	return opt.CompileASTFiles(src.Fset, src.Files(), h.Bindings)
}

func (h Host) preparedOptions(src *xgofront.Source, target compiler.Target) (compiler.Options, error) {
	opt := h.Options
	opt.Target = target
	if len(src.Declarations) != 0 || len(h.Frontend.Declarations) != 0 {
		opt.NativePackageName = func(path string) string {
			if pkg := src.Declarations[path]; pkg != nil {
				return pkg.Name()
			}
			// The compiler also validates bindings for unused packages.
			if name := typecheck.DeclarationName(h.Frontend.Declarations[path]); name != "" {
				return name
			}
			if h.Options.NativePackageName != nil {
				return h.Options.NativePackageName(path)
			}
			return ""
		}
	}
	opt.CheckSource = func(pkg *types.Package) error {
		if err := src.CheckImportConstants(pkg); err != nil {
			return err
		}
		if err := checkSourceAPI(pkg, src.Declarations[pkg.Path()]); err != nil || h.Options.CheckSource == nil {
			return err
		}
		return h.Options.CheckSource(pkg)
	}
	for name, dep := range src.Dependencies {
		patch, patched := opt.Patches[name]
		if patched != (dep.Patch != nil) || !maps.Equal(patch, dep.Patch) {
			return compiler.Options{}, fmt.Errorf("xgo: import %q: configure Host.Options.Patches to match the lowered patch", name)
		}
		if explicit, ok := h.Bindings[name].(ixgo2.SourcePackage); ok && !maps.Equal(explicit, dep.Files) {
			return compiler.Options{}, fmt.Errorf("xgo: import %q: lowered source and SourcePackage differ in %q", name, differingFile(dep.Files, explicit))
		}
	}
	if path, version := src.ModuleVersion(); path != "" || len(src.Dependencies) != 0 {
		opt = opt.WithModule(path, version, func(name string) (ixgo2.SourcePackage, fs.FS, error) {
			dep := src.Dependencies[name]
			return dep.Files, dep.Dir, nil
		})
	}
	return opt.WithInitImports(src.InitImports), nil
}

// LoadBytecode links a trusted image with the current host functions.
// Only explicitly configured targets constrain the image.
func (h Host) LoadBytecode(image []byte) (*ixgo2.Program, error) {
	if h.Options.Target == (compiler.Target{}) {
		h.Options.Target = h.Frontend.Target
	} else if h.Frontend.Target != (compiler.Target{}) {
		if _, err := h.resolveTarget(compiler.Target{}); err != nil {
			return nil, err
		}
	}
	return h.Options.LoadBytecode(image, h.Bindings)
}

// Resolve defaults after checking all explicit targets so an external tree
// can supply the platform when the host does not specify one.
func (h Host) resolveTarget(target compiler.Target) (compiler.Target, error) {
	for _, configured := range []compiler.Target{h.Frontend.Target, h.Options.Target} {
		if configured == (compiler.Target{}) {
			continue
		}
		if target != (compiler.Target{}) && target != configured {
			return compiler.Target{}, fmt.Errorf("xgo: conflicting targets %s/%s and %s/%s", target.GOOS, target.GOARCH, configured.GOOS, configured.GOARCH)
		}
		target = configured
	}
	return target.Resolve()
}
