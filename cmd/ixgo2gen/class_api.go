package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"fmt"
	"go/format"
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
	var source bytes.Buffer
	if err := classAPISource.Execute(&source, struct{ Package, Hook, Root, Work string }{pkg, c.prefix, strings.ToLower(c.root), strings.ToLower(c.wrapper)}); err != nil {
		return artifact{}, err
	}
	data, err := format.Source(source.Bytes())
	return artifact{filepath.Join(dir, "class_api_gen.go"), data}, err
}

// The framework can already import its generated model on the very first
// run. Supply it to go list without publishing anything until all checks pass.
// Only diagnostic labels depend on the types we are about to discover.
func (opt command) classOverlay(tmp string) (string, error) {
	c := classExport{prefix: cmp.Or(opt.hooks, "XGo"), root: "project", wrapper: "work"}
	if !validPackageName(c.prefix + "FieldPtr") {
		return "", fmt.Errorf("invalid hook prefix %q", c.prefix)
	}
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
