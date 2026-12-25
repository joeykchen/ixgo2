package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"slices"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/xgo"
)

const migrationHint = "Run -init with a new filename and review proxy_types for ixgo2"

// Only the named symbols receive an implementation. An import alone exposes
// type information to the compiler, never a callable package.
type manifest struct {
	build      sourcefs.Context                  // selection shared by all discovery and generation passes
	sourceSet  *token.FileSet                    // source positions shared by discovery and binding
	localCalls map[string][]string               // unresolved calls in each framework package
	assertions []interfaceAssertion              // optional capabilities used by shared Go files
	inline     map[string]map[string]loader.File // package and file name, parsed during import discovery
	classes    *classExport                      // inferred from a project with a native work interface
	archive    string                            // CLI-only name of an embedded XGo archive
	projects   map[string][]string               // project bases from gox.mod, grouped by framework package
	omit       []string                          // explicitly replaced XGo library packages
	Base       string                            `json:"base,omitempty"` // host package providing Bindings()
	Lifecycle  *xgo.ClassLifecycle               `json:"lifecycle,omitempty"`
	BuildTag   string                            `json:"build_tag,omitempty"`
	Package    string                            `json:"package,omitempty"`
	Imports    []string                          `json:"imports,omitempty"`
	Bindings   []packageBindings                 `json:"bindings,omitempty"`
}

// An object uses the host's existing instance. Resolve names a local Go
// function that projects an opaque handle onto the desired receiver.
type objectBinding struct {
	inherited         []string          // methods already supplied by the launcher or another receiver
	concrete          []string          // discovered methods outside the public work interface
	Storage           *objectStorage    `json:"storage,omitempty"`
	ScriptType        string            `json:"script_type,omitempty"`
	Symbols           map[string]string `json:"symbols,omitempty"`
	Resolve           string            `json:"resolve,omitempty"`
	Methods           []string          `json:"methods,omitempty"`
	Interface         string            `json:"interface,omitempty"`
	HandleMethods     []string          `json:"handle_methods,omitempty"`
	Exclude           []string          `json:"exclude,omitempty"`
	ExcludeInterfaces []string          `json:"exclude_interfaces,omitempty"`
	SkipUnsupported   bool              `json:"skip_unsupported,omitempty"`
	Value             bool              `json:"value,omitempty"`
	Payload           string            `json:"payload,omitempty"`
	Watch             bool              `json:"watch,omitempty"`
	Clone             string            `json:"clone,omitempty"`
	Mutating          []string          `json:"mutating,omitempty"`
	Unwrap            string            `json:"unwrap,omitempty"`
	Forward           []string          `json:"forward,omitempty"`
}

func (obj objectBinding) scriptType(name string) string {
	if obj.ScriptType != "" {
		return obj.ScriptType
	}
	return name
}

func (obj objectBinding) symbol(name, method string) string {
	if symbol := obj.Symbols[method]; symbol != "" {
		return symbol
	}
	return "Xgo" + name + method
}

type packageBindings struct {
	extension       *extensionPlan           // standalone public declarations and generated bridges
	extraPackage    bool                     // a whole package selected by a positional -host argument
	classWork       string                   // inferred work interface may have no callback uses
	Path            string                   `json:"path,omitempty"`
	Auto            bool                     `json:"auto,omitempty"`
	Exclude         []string                 `json:"exclude,omitempty"`
	SkipUnsupported bool                     `json:"skip_unsupported,omitempty"`
	Names           []string                 `json:"names,omitempty"`
	Literals        []string                 `json:"literals,omitempty"`
	Aliases         []string                 `json:"aliases,omitempty"`
	Scalars         map[string]string        `json:"scalars,omitempty"`
	Records         []string                 `json:"records,omitempty"`
	ProxyTypes      map[string][]string      `json:"proxy_types,omitempty"`
	Objects         map[string]objectBinding `json:"objects,omitempty"`
	Handles         []string                 `json:"handles,omitempty"`
	CallbackInputs  map[string]string        `json:"callback_inputs,omitempty"`
	UnwrapAny       bool                     `json:"unwrap_any,omitempty"`
	Unwrap          string                   `json:"unwrap,omitempty"`
	Adapters        []string                 `json:"adapters,omitempty"`
	Sources         []string                 `json:"sources,omitempty"`
	SourceFiles     []string                 `json:"source_files,omitempty"`
	NativeArgs      []string                 `json:"native_args,omitempty"`
	Effects         map[string]string        `json:"intrinsics,omitempty"` // exported name to explicit effect
}

func (g packageBindings) empty() bool {
	return len(g.Names)+len(g.Literals)+len(g.Aliases)+len(g.Scalars)+len(g.Records)+
		len(g.Sources)+len(g.SourceFiles)+len(g.Adapters)+len(g.ProxyTypes)+len(g.Objects) == 0
}

func validPackageName(name string) bool {
	return name != "_" && token.IsIdentifier(name)
}

func readManifest(file string) (manifest, error) {
	var m manifest
	data, err := os.ReadFile(file)
	if err != nil {
		return m, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		if usesLegacyReceiver(data) {
			return m, fmt.Errorf("%s: receiver, via and prefix were removed. %s", file, migrationHint)
		}
		return m, fmt.Errorf("%s: %w", file, err)
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return m, fmt.Errorf("%s: unexpected data after manifest", file)
	}
	if !validPackageName(m.Package) || len(m.Bindings) == 0 {
		return m, fmt.Errorf("%s: expected a target package and bindings", file)
	}
	for index, group := range m.Bindings {
		if group.Path == "" {
			return m, fmt.Errorf("%s: bindings[%d] is missing path", file, index)
		}
	}
	return m, nil
}

// Never turn a receiver group into a package-level grant by dropping
// its selector. Look for legacy keys only on a failed strict decode.
func usesLegacyReceiver(data []byte) bool {
	var old struct {
		Bindings []struct{ Receiver, Via, Prefix json.RawMessage }
	}
	if json.Unmarshal(data, &old) == nil {
		for _, g := range old.Bindings {
			if g.Receiver != nil || g.Via != nil || g.Prefix != nil {
				return true
			}
		}
	}
	return false
}

func (m manifest) importPaths(extra []string) []string {
	paths := append(slices.Clone(extra), m.Imports...)
	for _, group := range m.Bindings {
		paths = append(paths, group.Path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (m manifest) create(out string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
