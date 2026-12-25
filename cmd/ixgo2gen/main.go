// Command ixgo2gen generates host bindings, class adapters and XGo type archives for ixgo2.
package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/goplus/mod/modfile"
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
}

func run(flags *flag.FlagSet, args []string) error {
	var opt outputOptions
	dir := flags.String("dir", "", "working directory for go list (nearest gox.mod directory for -host, otherwise .)")
	host := flags.Bool("host", false, "generate NewHost from gox.mod and optional package or .go file arguments, or use -bind")
	flags.BoolVar(&opt.runtime, "runtime", false, "generate a separate runtime binding package for -host or -extension")
	hints := flags.String("hints", "", "Go file with framework directives for -host (defaults to GOFILE under go generate)")
	extension := flags.String("extension", "", "generate a standalone host extension from one import path and selected exports")
	objects := flags.Bool("objects", false, "discover host-owned object methods with -init or -host")
	classPkg := flags.String("classpkg", "", "class package directory relative to the working directory (default dyn<framework> under the host output)")
	hooks := flags.String("classhooks", "", "opt into prefixed field, clone and group hooks for project classes")
	flags.StringVar(&opt.image, "image", os.Getenv("IXGO2GEN_IMAGE"), "specialize runtime bindings for one bytecode image")
	flags.StringVar(&opt.overlay, "overlay", os.Getenv("IXGO2GEN_OVERLAY"), "write a go build overlay for -image")
	flags.BoolVar(&opt.check, "check", os.Getenv("IXGO2GEN_CHECK") == "1", "verify generated files without writing them (also IXGO2GEN_CHECK=1)")
	out := flags.String("o", "", "output archive (api.zip), directory for -host, or Go file (bindings_gen.go for -extension)")
	gox := flags.String("gox", "", "optional gox.mod relative to -dir")
	tags := flags.String("tags", "", "comma-separated Go build tags")
	goos := flags.String("goos", "js", "target GOOS")
	arch := flags.String("goarch", "wasm", "target GOARCH")
	xgolib := flags.Bool("xgolib", false, "include XGo support packages and common script functions with -host")
	bind := flags.String("bind", "", "optional JSON manifest of callable Go APIs")
	target := flags.String("target", "ixgo2", "generate ixgo2 bindings")
	initFile := flags.String("init", "", "discover bindings from gox.mod or Go import paths and create a new manifest")
	pkgName := flags.String("pkg", "", "host package name for discovery (defaults to the -host output directory name, GOPACKAGE or main)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *target == "framework" {
		return fmt.Errorf("-target framework was removed. %s", migrationHint)
	}
	if *target != "ixgo2" {
		return fmt.Errorf("unknown binding target %q", *target)
	}
	autoHost := *host && *bind == "" && !*objects
	if *hints != "" && !autoHost {
		return fmt.Errorf("-hints requires -host without -bind or -objects")
	}
	if opt.runtime && !*host && *extension == "" {
		return fmt.Errorf("-runtime requires -host or -extension")
	}
	if (opt.image != "" || opt.overlay != "") && (!opt.runtime || opt.image == "" || opt.overlay == "") {
		return fmt.Errorf("use -image and -overlay together with -runtime")
	}
	if *extension != "" {
		if *host || *objects || *xgolib || *classPkg != "" || *hooks != "" || *initFile != "" || *bind != "" || *gox != "" {
			return fmt.Errorf("-extension is independent of host and manifest discovery")
		}
		*out = cmp.Or(*out, "bindings_gen.go")
		if !validHostPath(*extension) || filepath.Ext(*out) != ".go" {
			return fmt.Errorf("-extension requires a package path and a .go output")
		}
	} else if *host && (filepath.Ext(*out) == "" || filepath.Clean(*out) == ".") {
		if name := filepath.Base(*out); name != "." {
			*pkgName = cmp.Or(*pkgName, name)
		}
		*out = filepath.Join(*out, "api.zip")
	} else {
		*out = cmp.Or(*out, "api.zip")
	}
	if *host && *initFile != "" {
		return fmt.Errorf("cannot combine -host and -init")
	}
	nativeClasses := *classPkg != "" || *hooks != ""
	if nativeClasses && (!*host || *objects) {
		return fmt.Errorf("-classpkg and -classhooks require -host without -objects")
	}
	if *xgolib && !autoHost {
		return fmt.Errorf("-xgolib requires -host without -bind or -objects")
	}
	discover := *initFile != "" || *host && *bind == ""
	if *objects && !discover {
		return fmt.Errorf("-objects requires discovery with -init or -host")
	}
	paths := flags.Args()
	var spec manifest
	var rules hostHints
	var err error
	if *host && *dir == "" && *gox == "" {
		*dir, err = findHostDir()
		if err != nil {
			return err
		}
	}
	*dir = cmp.Or(*dir, ".")
	if discover || *extension != "" {
		spec.Package = cmp.Or(*pkgName, os.Getenv("GOPACKAGE"), "main")
		if !validPackageName(spec.Package) {
			return fmt.Errorf("invalid host package %q", spec.Package)
		}
	}
	switch {
	case *extension != "":
		paths = []string{*extension}
	case discover:
		if opt.check && *initFile != "" {
			return fmt.Errorf("cannot combine -init and -check")
		}
		if *bind != "" {
			return fmt.Errorf("use -init separately from -bind")
		}
		if autoHost {
			rules, err = readHostHints(*hints)
			if err != nil {
				return err
			}
			if err := spec.addHostPackages(*dir, slices.Concat(rules.packages, paths)); err != nil {
				return err
			}
			paths = nil
		} else if len(paths) != 0 && (*gox != "" || *host) {
			return fmt.Errorf("use either -gox or explicit import paths for discovery")
		}
	case *bind != "":
		spec, err = readManifest(*bind)
		if err != nil {
			return err
		}
		if spec.Lifecycle != nil && !*host {
			return fmt.Errorf("lifecycle requires -host")
		}
	case len(paths) == 0:
		return fmt.Errorf("specify one or more Go import paths")
	}

	// Discover classes and embed the archive from the same gox.mod snapshot.
	var metadata []byte
	var mod *modfile.File
	var classes map[string][]string
	if *host || discover && len(paths) == 0 {
		*gox = cmp.Or(*gox, "gox.mod")
	}
	if *gox != "" {
		file := filepath.Join(*dir, *gox)
		metadata, err = os.ReadFile(file)
		if err != nil {
			return err
		}
		if discover || nativeClasses || spec.Lifecycle != nil {
			mod, err = modfile.Parse(file, metadata, nil)
			if err != nil {
				return err
			}
			classes, err = frameworkClasses(mod, discover)
			if err != nil {
				return err
			}
			if discover || nativeClasses {
				paths = append(paths, slices.Sorted(maps.Keys(classes))...)
			}
			if spec.Lifecycle != nil {
				spec.projects = classes
			}
		}
	}
	spec.build, err = sourcefs.NewContext(sourcefs.Target{GOOS: *goos, GOARCH: *arch}, sourcefs.Tags(*tags))
	if err != nil {
		return err
	}
	exports, err := spec.listExports(*dir, paths, *xgolib)
	if err != nil {
		return err
	}
	if *extension != "" {
		if err := spec.planExtension(exports, *extension, filepath.Dir(*out), flags.Args(), opt.runtime); err != nil {
			return err
		}
	}
	// Keep discovery separate from type-only imports and dependencies of
	// shared source files, which must not grant additional callable APIs.
	var roots []string
	if discover {
		roots = exports.paths()
	}
	if autoHost || nativeClasses {
		if err := spec.discoverClasses(mod, filepath.Dir(*out), *classPkg, *hooks, exports); err != nil {
			return err
		}
		if autoHost {
			explicit := spec.importPaths(nil)
			roots = slices.DeleteFunc(roots, func(p string) bool { return slices.Contains(explicit, p) })
			overrides, err := rules.resolve(mod, exports)
			if err != nil {
				return err
			}
			if err := spec.frameworkHints(exports, classes, roots, overrides); err != nil {
				return err
			}
		}
		if err := spec.bindSourceImports(*dir, exports, roots...); err != nil {
			return err
		}
		if err := spec.prepareClasses(mod, exports, discover); err != nil {
			return err
		}
	}
	if discover {
		if err := spec.discoverPackages(exports, roots, classes, *objects, os.Stderr); err != nil {
			return err
		}
		if *initFile != "" {
			return spec.create(*initFile)
		}
	}
	if *host {
		spec.archive = filepath.Base(*out)
	}
	return generateOutputs(*out, metadata, exports, spec, opt)
}

// A host can live in its own Go module inside a larger XGo project.
func findHostDir() (string, error) {
	start, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for dir := start; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "gox.mod")); !os.IsNotExist(err) {
			return dir, err
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("no gox.mod found in %s or its parents", start)
		}
	}
}

// Validate all artifacts before writing them.
func generateOutputs(out string, gox []byte, exports exportFiles, spec manifest, opt outputOptions) error {
	goOnly := filepath.Ext(out) == ".go"
	if goOnly && (spec.Package == "" || gox != nil) {
		return fmt.Errorf("a .go output requires -bind or -extension and omits -gox")
	}
	var archive []byte
	var err error
	if !goOnly && opt.image == "" {
		archive, err = exports.archive(gox)
		if err != nil {
			return err
		}
	}
	if spec.Package == "" {
		return opt.writeFile(out, archive)
	}

	filename := out
	if !goOnly {
		filename = filepath.Join(filepath.Dir(out), "bindings_gen.go")
	}
	runtimeFile := filepath.Join(filepath.Dir(filename), "runtime", filepath.Base(filename))
	g := newGenerator()
	if opt.runtime {
		path, err := packagePath(filepath.Dir(runtimeFile))
		if err != nil {
			return err
		}
		g.splitRuntime(path)
	}
	src, err := g.generateBindings(spec, exports, os.DirFS(filepath.Dir(out)), exports.Dirs)
	if err != nil {
		return err
	}
	if opt.image != "" {
		return opt.writeOverlay(runtimeFile, src, g.imports)
	}
	files := map[string][]byte{filename: src, runtimeFile: nil}
	if opt.runtime {
		files[runtimeFile] = src
		files[filename], err = g.frontendSource(spec)
		if err != nil {
			return err
		}
	}
	if c := spec.classes; c != nil {
		files[filepath.Join(c.dir, "classes_gen.go")] = c.source
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if files[name] == nil {
			if err := opt.removeRuntime(name); err != nil {
				return err
			}
			continue
		}
		if err := opt.writeFile(name, files[name]); err != nil {
			return err
		}
	}
	if goOnly {
		return nil
	}
	return opt.writeFile(out, archive)
}

// Remove only the runtime output paired with this generator invocation.
func (opt outputOptions) removeRuntime(name string) error {
	src, err := os.ReadFile(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(src, []byte(runtimeHeader)) {
		return nil
	}
	if opt.check {
		return fmt.Errorf("%s: obsolete runtime bindings, regenerate without -check", name)
	}
	return os.Remove(name)
}

func (opt outputOptions) writeFile(name string, want []byte) error {
	if !opt.check {
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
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
