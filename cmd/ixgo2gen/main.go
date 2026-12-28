// Command ixgo2gen generates host bindings, class adapters and XGo type archives for ixgo2.
package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"go/token"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

func main() {
	if err := run(flag.CommandLine, os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

type outputOptions struct {
	check, runtime bool
	image, overlay string
	classAPI       string
}

type command struct {
	outputOptions
	target                             buildcfg.Target
	tags                               string
	dir, gox, out, pkgName             string
	bind, require, initFile, extension string
	hints, classPkg, hooks             string
	host, objects, xgolib              bool
	reportSkipped                      bool
	args                               []string
}

func run(flags *flag.FlagSet, args []string) error {
	var opt command
	if err := opt.parse(flags, args); err != nil {
		return err
	}
	return opt.generate(flags.Output())
}

const usage = `Usage
  ixgo2gen host [flags] [package or Go file...]
  ixgo2gen ext [flags] package [export or Go file...]
  ixgo2gen trim -image file.ixb -overlay file.json [flags] [inputs...]
  ixgo2gen [flags] [inputs...]

trim specializes a split runtime for a host or -extension package.
Place flags before positional arguments.`

// Only the first argument selects a command. A leading -- keeps an import
// path literal even when it has the same name as a command.
func (opt *command) parse(flags *flag.FlagSet, args []string) error {
	var mode string
	if len(args) > 0 {
		switch args[0] {
		case "host", "ext", "trim":
			mode, args = args[0], args[1:]
		}
	}
	opt.flags(flags, mode)
	if err := flags.Parse(args); err != nil {
		return err
	}
	opt.args = flags.Args()
	return opt.resolve(mode, os.Getenv("GOPACKAGE"))
}

func (opt *command) flags(flags *flag.FlagSet, mode string) {
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if mode == "" {
		flags.BoolVar(&opt.host, "host", false, "generate NewHost from gox.mod and optional package or .go file arguments, or use -bind or -require")
		flags.StringVar(&opt.initFile, "init", "", "discover bindings from gox.mod or Go import paths and create a new manifest")
	}
	if mode == "" || mode == "trim" {
		flags.StringVar(&opt.extension, "extension", "", "select a standalone extension by package path")
	}
	if mode != "trim" {
		flags.BoolVar(&opt.runtime, "runtime", false, "generate a separate runtime binding package for a host or extension")
	}
	if mode != "ext" {
		flags.StringVar(&opt.hints, "hints", "", "Go file with framework directives (defaults to GOFILE under go generate)")
		flags.BoolVar(&opt.objects, "objects", false, "discover host-owned object methods")
		flags.StringVar(&opt.classPkg, "classpkg", "", "class package directory relative to the working directory (default dyn<framework> under the host output)")
		flags.StringVar(&opt.classAPI, "classapi", "", "emit the standard-library-only class model in this package directory")
		flags.StringVar(&opt.hooks, "classhooks", "", "class hook prefix (default XGo, - disables)")
		flags.StringVar(&opt.gox, "gox", "", "optional gox.mod relative to -dir")
		flags.BoolVar(&opt.xgolib, "xgolib", false, "include XGo support packages and common script functions")
		flags.StringVar(&opt.bind, "bind", "", "optional JSON manifest of callable Go APIs")
		flags.StringVar(&opt.require, "require", "", "reviewed JSON manifest of callable Go APIs")
	}
	flags.StringVar(&opt.dir, "dir", "", "working directory for go list (nearest gox.mod directory for hosts, otherwise .)")
	flags.StringVar(&opt.image, "image", os.Getenv("IXGO2GEN_IMAGE"), "specialize runtime bindings for one bytecode image")
	flags.StringVar(&opt.overlay, "overlay", os.Getenv("IXGO2GEN_OVERLAY"), "write a go build overlay for -image")
	flags.BoolVar(&opt.reportSkipped, "report-skipped", false, "report unsupported exports skipped by automatic host and extension selection on stderr")
	flags.BoolVar(&opt.check, "check", os.Getenv("IXGO2GEN_CHECK") == "1", "verify generated files without writing them (also IXGO2GEN_CHECK=1)")
	flags.StringVar(&opt.out, "o", "", "output archive (api.zip), host directory, or Go file (bindings_gen.go for extensions)")
	flags.StringVar(&opt.tags, "tags", "", "comma-separated Go build tags")
	flags.StringVar(&opt.target.GOOS, "goos", "js", "target GOOS")
	flags.StringVar(&opt.target.GOARCH, "goarch", "wasm", "target GOARCH")
	flags.StringVar(&opt.pkgName, "pkg", "", "package name for discovery (defaults to the host output directory name, GOPACKAGE or main)")
}

func (opt command) manifestFile() string {
	return cmp.Or(opt.require, opt.bind)
}

func (opt command) hasManifest() bool { return opt.manifestFile() != "" }

func (opt *command) discover() bool { return opt.initFile != "" || opt.host && !opt.hasManifest() }
func (opt *command) autoHost() bool { return opt.host && !opt.hasManifest() && !opt.objects }
func (opt *command) nativeClasses() bool {
	return opt.classPkg != "" || opt.hooks != "" || opt.classAPI != ""
}

// Resolve option combinations and defaults before locating files or loading packages.
func (opt *command) resolve(mode, goPackage string) error {
	if opt.bind != "" && opt.require != "" {
		return fmt.Errorf("-bind and -require are mutually exclusive")
	}
	switch mode {
	case "host":
		opt.host = true
	case "ext":
		if len(opt.args) == 0 || opt.args[0] == "" {
			return fmt.Errorf("ext requires a package path")
		}
		opt.extension, opt.args = opt.args[0], opt.args[1:]
	case "trim":
		opt.host, opt.runtime = opt.extension == "", true
	}
	discover, autoHost := opt.discover(), opt.autoHost()
	// Leave dir empty for parent lookup only when -host omits both -dir and -gox.
	if !opt.host || opt.gox != "" {
		opt.dir = cmp.Or(opt.dir, ".")
	}
	if opt.host || discover && len(opt.args) == 0 {
		opt.gox = cmp.Or(opt.gox, "gox.mod")
	}

	specialize := mode == "trim" || opt.image != "" || opt.overlay != ""
	switch {
	case opt.hints != "" && !autoHost:
		return fmt.Errorf("-hints requires -host without -bind or -require or -objects")
	case opt.runtime && !opt.host && opt.extension == "":
		return fmt.Errorf("-runtime requires -host or -extension")
	case specialize && (!opt.runtime || opt.image == "" || opt.overlay == ""):
		return fmt.Errorf("use -image and -overlay together with trim or -runtime")
	case opt.extension != "":
		if opt.gox != "" || opt.initFile != "" || opt.hasManifest() || opt.objects || opt.xgolib || opt.nativeClasses() {
			return fmt.Errorf("-extension is independent of host and manifest discovery")
		}
		opt.out = cmp.Or(opt.out, "bindings_gen.go")
		if !validHostPath(opt.extension) || filepath.Ext(opt.out) != ".go" {
			return fmt.Errorf("-extension requires a package path and a .go output")
		}
	case opt.initFile != "" && (opt.host || opt.check || opt.hasManifest()):
		return fmt.Errorf("use -init separately from -host, -check and -bind or -require")
	case opt.nativeClasses() && (!opt.host || opt.objects):
		return fmt.Errorf("-classpkg, -classapi and -classhooks require -host without -objects")
	case opt.classAPI != "" && opt.hooks == "-":
		return fmt.Errorf("-classapi requires class hooks")
	case opt.hooks != "" && opt.hooks != "-" && (!token.IsIdentifier(opt.hooks) || !token.IsExported(opt.hooks)):
		return fmt.Errorf("-classhooks requires an exported prefix, got %q", opt.hooks)
	case opt.xgolib && (!opt.host || opt.objects):
		return fmt.Errorf("-xgolib requires -host without -objects")
	case opt.objects && !discover:
		return fmt.Errorf("-objects requires discovery with -init or -host")
	case discover && !autoHost && opt.gox != "" && len(opt.args) != 0:
		return fmt.Errorf("use either -gox or explicit import paths for discovery")
	case !discover && !opt.hasManifest() && len(opt.args) == 0:
		return fmt.Errorf("specify one or more Go import paths")
	case opt.initFile == "" && filepath.Ext(opt.out) == ".go" && (!opt.hasManifest() || opt.gox != ""):
		return fmt.Errorf("a .go output requires -bind or -require or -extension and omits -gox")
	case opt.host && (filepath.Ext(opt.out) == "" || filepath.Clean(opt.out) == "."):
		if name := filepath.Base(opt.out); name != "." {
			opt.pkgName = cmp.Or(opt.pkgName, name)
		}
		opt.out = filepath.Join(opt.out, "api.zip")
	default:
		opt.out = cmp.Or(opt.out, "api.zip")
	}
	if discover || opt.extension != "" {
		opt.pkgName = cmp.Or(opt.pkgName, goPackage, "main")
		if !validPackageName(opt.pkgName) {
			return fmt.Errorf("invalid host package %q", opt.pkgName)
		}
	} else {
		opt.pkgName = "" // An archive has no package, and a manifest supplies its own.
	}
	return nil
}

func (opt command) generate(diagnostics io.Writer) error {
	build, err := sourcefs.NewContext(opt.target, sourcefs.Tags(opt.tags))
	if err != nil {
		return err
	}
	if opt.dir == "" {
		opt.dir, err = findParent(".", "gox.mod")
		if err != nil {
			return err
		}
		if opt.dir == "" {
			return fmt.Errorf("no gox.mod found in the current directory or its parents")
		}
	}
	exports := newExports(build)
	paths := opt.args
	spec := newManifest(opt.pkgName)
	var rules hostHints
	discover, autoHost := opt.discover(), opt.autoHost()
	switch {
	case opt.extension != "":
		paths = []string{opt.extension}
	case autoHost:
		rules, err = readHostHints(opt.hints)
		if err != nil {
			return err
		}
		if err := spec.addHostPackages(exports, opt.dir, slices.Concat(rules.packages, paths)); err != nil {
			return err
		}
		paths = nil
	case opt.hasManifest():
		spec, err = readManifest(opt.manifestFile())
		if err != nil {
			return err
		}
		if spec.Lifecycle != nil && !opt.host {
			return fmt.Errorf("lifecycle requires -host")
		}
	}

	// Discover classes and embed the archive from the same gox.mod snapshot.
	var metadata []byte
	var mod *modfile.File
	var classes map[string][]string
	if opt.gox != "" {
		opt.gox = filepath.Join(opt.dir, opt.gox)
		metadata, err = os.ReadFile(opt.gox)
		if err != nil {
			return err
		}
		classImports := discover || opt.nativeClasses()
		if classImports || spec.Lifecycle != nil {
			mod, err = modfile.Parse(opt.gox, metadata, nil)
			if err != nil {
				return err
			}
			classes, err = frameworkClasses(mod, discover)
			if err != nil {
				return err
			}
			if classImports {
				paths = append(paths, slices.Sorted(maps.Keys(classes))...)
			}
			if spec.Lifecycle != nil {
				spec.projects = classes
			}
		}
	}
	// Make the package available for type checking without granting
	// sibling functions or hiding an existing framework from discovery.
	spec.instances = rules.instances
	for _, rule := range rules.instances {
		if _, framework := classes[rule.path]; !framework {
			spec.Imports = append(spec.Imports, rule.path)
		}
	}
	if opt.classAPI != "" {
		tmp, err := os.MkdirTemp("", "ixgo2gen-classapi-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		exports.Overlay, err = opt.classOverlay(tmp)
		if err != nil {
			return err
		}
	}
	if err := spec.listExports(exports, opt.dir, paths, opt.xgolib); err != nil {
		return err
	}
	if opt.reportSkipped {
		spec.skipped = &skipReport{out: diagnostics, positions: exports.Positions}
	}
	// Even a standard-library-only go list reads the enclosing module.
	if dir, err := findParent(opt.dir, "go.mod"); err != nil {
		return err
	} else if dir != "" {
		exports.Inputs = append(exports.Inputs, filepath.Join(dir, "go.mod"))
	}
	exports.Inputs = append(exports.Inputs, opt.manifestFile(), opt.gox, opt.hints, rules.goFile, opt.image)
	genDir := filepath.Dir(opt.out)
	if opt.extension != "" {
		if err := spec.planExtension(exports, opt.extension, exports.DirFS(genDir), opt.args, opt.runtime); err != nil {
			return err
		}
	}
	// Keep discovery separate from type-only imports and dependencies of
	// shared source files, which must not grant additional callable APIs.
	var roots []string
	if discover {
		roots = exports.paths()
	}
	if autoHost || opt.nativeClasses() {
		if err := spec.discoverClasses(mod, genDir, opt.classPkg, opt.hooks, exports); err != nil {
			return err
		}
		if opt.classAPI != "" && spec.classes == nil {
			return fmt.Errorf("-classapi requires a framework with one project and one work interface")
		}
		if autoHost {
			explicit := spec.importPaths(nil)
			roots = slices.DeleteFunc(roots, func(p string) bool { return slices.Contains(explicit, p) })
			overrides, err := rules.resolve(mod, exports)
			if err != nil {
				return err
			}
			if err := spec.frameworkHints(exports, classes, roots, overrides, genDir); err != nil {
				return err
			}
		}
		if err := spec.bindSourceImports(opt.dir, exports, roots...); err != nil {
			return err
		}
		if err := spec.prepareClasses(mod, exports, discover); err != nil {
			return err
		}
	}
	if discover {
		if err := spec.discoverPackages(exports.Index, roots, classes, opt.objects, diagnostics); err != nil {
			return err
		}
		if opt.initFile != "" {
			return spec.create(opt.initFile)
		}
	}
	if opt.host {
		spec.archive = filepath.Base(opt.out)
	}
	return generateOutputs(opt.out, metadata, exports, spec, opt.outputOptions)
}

// A host can live in its own Go module inside a larger XGo project.
func findParent(start, name string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return dir, err
		}
		if filepath.Dir(dir) == dir {
			return "", nil
		}
		dir = filepath.Dir(dir)
	}
}

// Validate all artifacts before writing them.
func generateOutputs(out string, gox []byte, exports exportFiles, spec manifest, opt outputOptions) error {
	goOnly := filepath.Ext(out) == ".go"
	var archive []byte
	var err error
	if !goOnly && opt.image == "" {
		archive, err = exports.archive(gox)
		if err != nil {
			return err
		}
	}
	if spec.Package == "" {
		if archive == nil {
			return fmt.Errorf("missing archive for %s", out)
		}
		return opt.publish(exports.Inputs, artifact{out, archive})
	}

	filename := out
	if !goOnly {
		filename = filepath.Join(filepath.Dir(out), "bindings_gen.go")
	}
	runtimeFile := filepath.Join(filepath.Dir(filename), "runtime", filepath.Base(filename))
	g := newGenerator()
	if opt.image != "" {
		if err := g.selectImage(opt.image); err != nil {
			return err
		}
	}
	if opt.runtime {
		path, err := exports.packagePath(filepath.Dir(runtimeFile))
		if err != nil {
			return err
		}
		g.splitRuntime(path)
	}
	src, err := g.generateBindings(spec, exports.Index, exports.DirFS(filepath.Dir(out)))
	if err != nil {
		return err
	}
	if opt.image != "" {
		return opt.writeOverlay(runtimeFile, src, exports.Inputs)
	}
	files := []artifact{{filename, src}}
	if opt.runtime {
		files[0].data, err = g.frontendSource(spec)
		if err != nil {
			return err
		}
		files = append(files, artifact{runtimeFile, src})
	} else {
		// Remove only the obsolete binding paired with this invocation.
		old, err := os.ReadFile(runtimeFile)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if bytes.HasPrefix(old, []byte(runtimeHeader)) {
			files = append(files, artifact{runtimeFile, nil})
		}
	}
	if c := spec.classes; c != nil {
		files = append(files, artifact{filepath.Join(c.dir, "classes_gen.go"), c.source})
		if opt.classAPI != "" {
			api, err := c.classAPI(opt.classAPI)
			if err != nil {
				return err
			}
			files = append(files, api)
		}
	}
	if archive != nil {
		files = append(files, artifact{out, archive})
	}
	return opt.publish(exports.Inputs, files...)
}

type artifact struct {
	name string
	data []byte // nil removes a paired, obsolete runtime binding
}

// Preserve duplicate destinations until the entire plan has been checked.
func (opt outputOptions) publish(inputs []string, files ...artifact) error {
	paths := make([]string, len(files))
	var reserved []string
	defer func() {
		for _, name := range reserved {
			os.Remove(name)
		}
	}()
	for i, file := range files {
		paths[i] = file.name
		if !opt.check && file.data != nil {
			if err := reserveOutput(file.name, &reserved); err != nil {
				return err
			}
		}
	}
	if err := fsys.CheckOutputs(inputs, paths...); err != nil {
		return err
	}
	for _, file := range files {
		if err := file.apply(opt.check); err != nil {
			return err
		}
	}
	reserved = nil
	return nil
}

// On a case-folding filesystem two different missing names may designate
// the same file. Reserve them before comparing file IDs. Only names created
// by this invocation can be removed on failure.
func reserveOutput(name string, reserved *[]string) error {
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	*reserved = append(*reserved, name)
	return f.Close()
}

func (file artifact) apply(check bool) error {
	name, want := file.name, file.data
	if want == nil {
		if check {
			return fmt.Errorf("%s: obsolete runtime bindings, regenerate without -check", name)
		}
		return os.Remove(name)
	}
	if !check {
		return os.WriteFile(name, want, 0644)
	}
	got, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%s: stale generated file, regenerate without -check", name)
	}
	return nil
}
