// Command ixgo2gen generates host bindings, class adapters and XGo type archives for ixgo2.
package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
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
	if err := run(flag.CommandLine, os.Args[1:]); err != nil && err != flag.ErrHelp {
		log.Fatal(err)
	}
}

type outputOptions struct {
	check, runtime bool
	image, overlay string
}

type command struct {
	outputOptions
	target                   buildcfg.Target
	tags                     string
	dir, gox, out, pkgName   string
	mode, require, extension string
	hints, classPkg          string
	hooks                    *classHooks
	objects, xgolib          bool
	reportSkipped            bool
	args                     []string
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
  ixgo2gen api [flags] [package...]
  ixgo2gen init -o manifest.json [flags] [package...]

trim specializes a split runtime for a host or -extension package.
Place flags before positional arguments.`

func (opt *command) parse(flags *flag.FlagSet, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command\n%s", usage)
	}
	mode := args[0]
	switch mode {
	case "-h", "--help":
		fmt.Fprintln(flags.Output(), usage)
		return flag.ErrHelp
	case "host", "ext", "trim", "api", "init":
	default:
		return fmt.Errorf("unknown command %q\n%s", mode, usage)
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), usage)
		flags.PrintDefaults()
	}
	if mode == "trim" {
		flags.StringVar(&opt.extension, "extension", "", "specialize an extension instead of a host")
	} else if mode == "host" || mode == "ext" {
		flags.BoolVar(&opt.runtime, "runtime", false, "generate a separate runtime binding package")
	}
	if mode == "host" || mode == "trim" {
		flags.StringVar(&opt.hints, "hints", "", "Go file with framework directives (defaults to GOFILE under go generate)")
		flags.StringVar(&opt.classPkg, "classpkg", "", "class package directory relative to the working directory (default dyn<framework> under the host output)")
		flags.Func("classhooks", "class hooks Prefix[:name,fields,clone,groups] (infer from entry interfaces, fall back to XGo, - disables)", func(value string) error {
			hooks, err := parseClassHooks(value)
			opt.hooks = hooks
			return err
		})
		flags.BoolVar(&opt.xgolib, "xgolib", false, "include XGo support packages and common script functions")
	}
	if mode != "ext" {
		flags.StringVar(&opt.gox, "gox", "", "optional gox.mod relative to -dir")
		if mode != "init" {
			flags.StringVar(&opt.require, "require", "", "reviewed JSON manifest of callable Go APIs")
		}
	}
	if mode == "init" {
		flags.BoolVar(&opt.objects, "objects", false, "discover host-owned object methods")
	} else {
		flags.BoolVar(&opt.check, "check", os.Getenv("IXGO2GEN_CHECK") == "1", "verify generated files without writing them (also IXGO2GEN_CHECK=1)")
	}
	if mode != "api" {
		flags.StringVar(&opt.pkgName, "pkg", "", "generated package name (defaults to the host output directory name, GOPACKAGE or main)")
	}
	if mode == "host" || mode == "ext" || mode == "trim" {
		flags.StringVar(&opt.image, "image", os.Getenv("IXGO2GEN_IMAGE"), "specialize runtime bindings for one bytecode image")
		flags.StringVar(&opt.overlay, "overlay", os.Getenv("IXGO2GEN_OVERLAY"), "write a go build overlay for -image")
		flags.BoolVar(&opt.reportSkipped, "report-skipped", false, "report unsupported exports skipped by discovery")
	}
	flags.StringVar(&opt.dir, "dir", "", "working directory for go list (nearest gox.mod directory for hosts, otherwise .)")
	flags.StringVar(&opt.out, "o", "", "output manifest, archive, host directory or Go file")
	flags.StringVar(&opt.tags, "tags", "", "comma-separated Go build tags")
	flags.StringVar(&opt.target.GOOS, "goos", "js", "target GOOS")
	flags.StringVar(&opt.target.GOARCH, "goarch", "wasm", "target GOARCH")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	opt.mode, opt.args = mode, flags.Args()
	return opt.resolve(os.Getenv("GOPACKAGE"))
}

func (opt *command) hasClassOptions() bool {
	return opt.classPkg != "" || opt.hooks != nil
}

// Resolve option combinations and defaults before locating files or loading packages.
func (opt *command) resolve(goPackage string) error {
	trim := opt.mode == "trim"
	if opt.mode == "ext" {
		if len(opt.args) == 0 {
			return fmt.Errorf("ext requires a package path")
		}
		opt.extension, opt.args = opt.args[0], opt.args[1:]
	}
	// Trimming uses exactly the corresponding host or extension plan.
	if trim {
		opt.mode, opt.runtime = "host", true
		if opt.extension != "" {
			opt.mode = "ext"
			if opt.gox != "" || opt.require != "" || opt.xgolib || opt.hasClassOptions() || opt.hints != "" {
				return fmt.Errorf("-extension cannot be combined with host options")
			}
		}
	}
	if (trim || opt.image != "" || opt.overlay != "") && (!opt.runtime || opt.image == "" || opt.overlay == "") {
		return fmt.Errorf("use -image and -overlay together with trim or -runtime")
	}
	if opt.mode != "host" || opt.gox != "" {
		opt.dir = cmp.Or(opt.dir, ".")
	}
	switch opt.mode {
	case "ext":
		opt.out = cmp.Or(opt.out, "bindings_gen.go")
		if !validHostPath(opt.extension) || filepath.Ext(opt.out) != ".go" {
			return fmt.Errorf("ext requires a package path and a .go output")
		}
	case "init":
		if opt.out == "" || os.Getenv("IXGO2GEN_CHECK") == "1" {
			return fmt.Errorf("init requires -o and cannot run in check mode")
		}
		if len(opt.args) == 0 {
			opt.gox = cmp.Or(opt.gox, "gox.mod")
		} else if opt.gox != "" {
			return fmt.Errorf("use either -gox or explicit import paths for discovery")
		}
	case "host":
		if opt.hints != "" && opt.require != "" {
			return fmt.Errorf("-hints requires automatic host discovery without -require")
		}
		opt.gox = cmp.Or(opt.gox, "gox.mod")
		if filepath.Ext(opt.out) == ".go" {
			return fmt.Errorf("host requires a directory or archive output")
		}
		if filepath.Ext(opt.out) == "" || filepath.Clean(opt.out) == "." {
			if name := filepath.Base(opt.out); name != "." {
				opt.pkgName = cmp.Or(opt.pkgName, name)
			}
			opt.out = filepath.Join(opt.out, "api.zip")
		}
	case "api":
		if opt.require == "" && len(opt.args) == 0 {
			return fmt.Errorf("specify one or more Go import paths or -require")
		}
		if filepath.Ext(opt.out) == ".go" && (opt.require == "" || opt.gox != "") {
			return fmt.Errorf("a .go output requires -require and omits -gox")
		}
		opt.out = cmp.Or(opt.out, "api.zip")
	}
	if opt.mode == "api" || opt.require != "" {
		opt.pkgName = "" // An archive has no package, and a manifest supplies its own.
	} else {
		opt.pkgName = cmp.Or(opt.pkgName, goPackage, "main")
		if !validPackageName(opt.pkgName) {
			return fmt.Errorf("invalid host package %q", opt.pkgName)
		}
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
	autoHost := opt.mode == "host" && opt.require == ""
	discover := autoHost || opt.mode == "init"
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
	case opt.require != "":
		spec, err = readManifest(opt.require)
		if err != nil {
			return err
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
		if discover || opt.hasClassOptions() {
			mod, err = modfile.Parse(opt.gox, metadata, nil)
			if err != nil {
				return err
			}
			classes, err = frameworkClasses(mod, discover)
			if err != nil {
				return err
			}
			paths = append(paths, slices.Sorted(maps.Keys(classes))...)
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
	exports.Inputs = append(exports.Inputs, opt.require, opt.gox, opt.hints, rules.goFile, opt.image)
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
	if autoHost || opt.hasClassOptions() {
		if err := spec.discoverClasses(mod, genDir, opt.classPkg, opt.hooks, exports); err != nil {
			return err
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
		if opt.mode == "init" {
			return spec.create(opt.out)
		}
	}
	if opt.mode == "host" {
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
