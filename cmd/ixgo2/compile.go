package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/fsys"
	"github.com/joeykchen/ixgo2/fsys/txtar"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func compileInputs(names []string, host xgo.Host, useXGo bool, outputs ...string) (*ixgo2.Program, error) {
	first := names[0]
	compile := func(root fs.FS) (*ixgo2.Program, error) {
		if useXGo {
			return host.CompileFS(root)
		}
		return fsys.CompileWithOptions(root, host.Bindings, host.Options)
	}
	if len(names) == 1 {
		if info, err := os.Stat(first); err == nil && info.IsDir() {
			dir, err := os.OpenRoot(first)
			if err != nil {
				return nil, err
			}
			defer dir.Close()
			root, err := fsys.GuardOutputs(dir.FS(), outputs...)
			if err != nil {
				return nil, err
			}
			return compile(root)
		}
	}
	if err := fsys.CheckOutputs(names, outputs...); err != nil {
		return nil, err
	}
	if len(names) == 1 {
		switch filepath.Ext(first) {
		case ".ixb":
			if host.Options.UseModuleVersion || host.Options.Target != (compiler.Target{}) {
				return nil, fmt.Errorf("cannot change the target or language version of compiled bytecode")
			}
			return cli.LoadBytecode(first, host.Bindings)
		case ".txtar":
			data, err := os.ReadFile(first)
			if err != nil {
				return nil, err
			}
			entry := "prog.go"
			if useXGo {
				entry = "prog.xgo"
			}
			archive, err := txtar.SplitFiles(data, entry)
			if err != nil {
				return nil, err
			}
			root, err := archive.FS()
			if err != nil {
				return nil, err
			}
			return compile(root)
		}
	}
	return compileSources(names, host, useXGo || isXGo(first))
}

func compileSources(names []string, host xgo.Host, useXGo bool) (*ixgo2.Program, error) {
	// Explicit source lists skip directory discovery and build constraints.
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		key := filepath.Clean(name)
		if useXGo && isXGo(name) {
			key = filepath.Base(key)
		} else if useXGo || filepath.Ext(name) != ".go" {
			return nil, fmt.Errorf("unsupported source file %q (use .go or .xgo/.gop files from one package)", name)
		}
		if _, ok := files[key]; ok {
			return nil, fmt.Errorf("duplicate source file %q", key)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		files[key] = data
	}
	if useXGo {
		return host.Compile(files)
	}
	return host.Options.CompileFiles(sourcefs.Strings(files), host.Bindings)
}

func isXGo(name string) bool {
	ext := filepath.Ext(name)
	return ext == ".xgo" || ext == ".gop"
}
