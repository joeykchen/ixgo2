package main

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"
	"text/template"
)

// A framework may need the protocol in its core, below the package that
// imports it and embeds its concrete types. Keep this side standard-library
// only so a native build never links the interpreter.
func (c *classExport) classAPI(dir string) (artifact, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return artifact{}, err
	}
	pkg := filepath.Base(abs)
	if !validPackageName(pkg) {
		return artifact{}, fmt.Errorf("-classapi requires a Go package directory, got %q", dir)
	}
	data, err := renderClass(classAPISource, struct{ Package, Hook, Root, Work string }{
		pkg, c.prefix, strings.ToLower(c.root), strings.ToLower(c.wrapper),
	})
	return artifact{filepath.Join(dir, "class_api_gen.go"), data}, err
}

// The framework can already import its generated model on the very first
// run. Supply it to go list without publishing anything until all checks pass.
// Only diagnostic labels depend on the types we are about to discover.
func (opt command) classOverlay(tmp string) (string, error) {
	c := classExport{prefix: classHookPrefix(opt.hooks), root: "project", wrapper: "work"}
	api, err := c.classAPI(opt.classAPI)
	if err != nil {
		return "", err
	}
	o := outputOptions{overlay: filepath.Join(tmp, "overlay.json")}
	return o.overlay, o.writeOverlay(api.name, api.data, nil)
}

//go:embed class_api.go.tmpl
var classAPITemplate string

var classAPISource = template.Must(template.New("classAPI").Parse(classAPITemplate))
