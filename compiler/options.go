package compiler

import (
	"go/types"
	"io/fs"
	"maps"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/runtime"
)

const scriptPath = typekey.ScriptPath

// Target selects Go files and runtime platform constants.
type Target = buildcfg.Target

// SourceLoader returns a package and its embed root. Nil files and a nil
// error leave the import to the next loader.
type SourceLoader func(path string) (runtime.SourcePackage, fs.FS, error)

// Options configures the root package. The zero value uses strict Go checks.
type Options struct {
	// Classes describes a class project. The compiler snapshots the plan
	// and resolves its slots and method targets against the checked root package.
	Classes *runtime.ClassPlan
	// ExecutionTracker attaches a shared session at compile or load time.
	// Bytecode never saves a live session or its callbacks.
	ExecutionTracker *runtime.ExecutionTracker
	Assets           fs.FS
	// ScopedExits explicitly authorizes skipping callbacks that only
	// perform the indicated non-nil receiver exit. See ScopedExit.
	ScopedExits []runtime.ScopedExit
	// Memoize reuses pure scalar results and verified state updates within
	// a recursive call graph. A hit costs one call instruction.
	// Leave disabled to preserve unoptimized instruction counts.
	// A build with ixgo2_nomemo rejects this option and memoized images.
	Memoize bool
	// ExposeMethods lets the host bind exported methods of script values
	// returned through any or created via Named. It also keeps root package
	// constants and supported type descriptions for Const and Type.
	ExposeMethods bool
	// ScalarType can bind package-level named scalar results to Go types.
	// Return nil to leave a type unbound. Bindings must match the package
	// path, name, and underlying kind. The root package path is its name.
	ScalarType func(path, name string, underlying reflect.Type) reflect.Type
	// StructType binds a non-generic package-level script struct carried
	// through any. The script type must have no methods and only exported,
	// non-embedded fields of built-in scalar types. Aliases use their target.
	// Return nil to skip binding, or a Go struct with the same package path,
	// name, fields and tags, and no exported value or pointer methods.
	StructType func(path, name string, underlying reflect.Type) reflect.Type
	// AllowUnused accepts unused locals and imports, and omits unreferenced
	// private package functions without bodies. All referenced symbols must still resolve.
	AllowUnused bool
	// Target selects the compilation platform and constrains bytecode loads.
	// The zero value compiles for the host and accepts any image target.
	Target Target
	// UseModuleVersion checks filesystem packages against their go.mod
	// language version. Without a go directive the current toolchain applies.
	UseModuleVersion bool
	module           buildcfg.Module
	moduleSource     SourceLoader
	initImports      map[string][]string
	// BuildTags adds constraints when selecting Go files from a filesystem.
	BuildTags []string
	// ImportSource handles imports after explicit bindings and the local
	// module, before the built-in loader.
	ImportSource SourceLoader
	// NativePackageName resolves the declared Go name of a package supplied
	// only by native symbols. Return "" to use the last import path element.
	// Source files and reflected types already supply their own names.
	NativePackageName func(path string) string
	// CheckSource may verify a reachable source package against an external
	// API after binding native symbols and checking any patch. The package
	// is read-only. A non-nil error aborts compilation.
	CheckSource func(*types.Package) error
	// Patches add declarations to SourcePackage bindings at their existing paths.
	// The patch can import its own path to access the unmodified base.
	Patches map[string]runtime.SourcePackage
}

// FromHost derives editable compile options and bindings from a runtime host.
// A pinned Target also selects the compiler platform. Build-only settings
// such as patches or tags can be added to the result.
func FromHost(host runtime.Host) (Options, runtime.Bindings, error) {
	target, err := buildcfg.ParseTarget(host.Target)
	if err != nil {
		return Options{}, nil, err
	}
	opt, b, err := host.Snapshot()
	if err != nil {
		return Options{}, nil, err
	}
	return Options{
		Target: target, ExecutionTracker: opt.ExecutionTracker, ScopedExits: opt.ScopedExits,
		ScalarType: opt.ScalarType, StructType: opt.StructType,
	}, b, nil
}

// Clone gives a new build its own tags, exit rules, source patches and
// initialization dependencies. Callbacks, assets and the tracker stay shared.
func (opt Options) Clone() Options {
	opt.Classes = opt.Classes.Clone()
	opt.BuildTags = slices.Clone(opt.BuildTags)
	opt.ScopedExits = slices.Clone(opt.ScopedExits)
	opt.Patches = maps.Clone(opt.Patches)
	for path, files := range opt.Patches {
		opt.Patches[path] = maps.Clone(files)
	}
	opt.initImports = maps.Clone(opt.initImports)
	for path, names := range opt.initImports {
		opt.initImports[path] = slices.Clone(names)
	}
	return opt
}

func (opt Options) loadOptions() engine.LoadOptions {
	return engine.WithPatches(engine.LoadOptions{
		ExecutionTracker: opt.ExecutionTracker,
		ScopedExits:      opt.ScopedExits,
		ScalarType:       opt.ScalarType,
		StructType:       opt.StructType,
	}, opt.Patches)
}

// LoadBytecode reuses the host settings from compilation. Runtime-only
// hosts can use [runtime.LoadOptions.LoadBytecode] directly.
func (opt Options) LoadBytecode(data []byte, bindings runtime.Bindings) (*runtime.Program, error) {
	var target string
	if opt.Target != (Target{}) {
		if _, err := opt.Target.Resolve(); err != nil {
			return nil, err
		}
		target = opt.Target.GOOS + "/" + opt.Target.GOARCH
	}
	p, err := image.Load(data, opt.loadOptions(), bindings)
	if err != nil {
		return nil, err
	}
	if err := image.CheckTarget(p, target); err != nil {
		return nil, err
	}
	return p, nil
}

// WithModule sets the root language version (for example "go1.21") and
// installs the module loader. Only packages from a directory in this
// module inherit its version. Explicit files (nil root) and ImportSource
// fallbacks keep their own semantics.
func (opt Options) WithModule(path, goVersion string, load SourceLoader) Options {
	opt.module = buildcfg.Module{Path: path, GoVersion: goVersion}
	opt.moduleSource = load
	return opt
}

// WithInitImports adds initialization dependencies by importer
// path. The empty key denotes the entry package. Only reachable importers
// contribute edges. The compiler borrows the map and its slices.
func (opt Options) WithInitImports(imports map[string][]string) Options {
	switch {
	case len(opt.initImports) == 0:
		opt.initImports = imports
	case len(imports) != 0:
		opt.initImports = maps.Clone(opt.initImports)
		for path, names := range imports {
			opt.initImports[path] = slices.Concat(opt.initImports[path], names)
		}
	}
	return opt
}
