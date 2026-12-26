// Package gen describes ixgo2gen binding manifests in Go. Marshal a HostSpec
// with encoding/json and pass the result to ixgo2gen with -bind.
package gen

import "github.com/joeykchen/ixgo2/xgo"

// HostSpec selects the target package and its binding groups. Imports supply
// type information. Bindings select the symbols available to scripts.
type HostSpec struct {
	Base      string              `json:"base,omitempty"` // host package providing Bindings()
	Lifecycle *xgo.ClassLifecycle `json:"lifecycle,omitempty"`
	BuildTag  string              `json:"build_tag,omitempty"`
	Package   string              `json:"package,omitempty"`
	Imports   []string            `json:"imports,omitempty"`
	Bindings  []Package           `json:"bindings,omitempty"`
}

// Package grants access to symbols in one Go import path. Multiple groups
// may select distinct symbols in the same package. Argument and result
// conversions apply only to their group. [Handle] and [Value] infer Path
// from the first receiver. Both use the defining type for a Go alias.
// To bind an alias by its own spelling, set Path and Objects explicitly.
type Package struct {
	Path            string              `json:"path,omitempty"`
	Auto            bool                `json:"auto,omitempty"`
	Exclude         []string            `json:"exclude,omitempty"`
	SkipUnsupported bool                `json:"skip_unsupported,omitempty"`
	Names           []string            `json:"names,omitempty"`
	Literals        []string            `json:"literals,omitempty"`
	Aliases         []string            `json:"aliases,omitempty"`
	Scalars         map[string]string   `json:"scalars,omitempty"`
	Records         []string            `json:"records,omitempty"`
	ProxyTypes      map[string][]string `json:"proxy_types,omitempty"`
	Objects         map[string]Object   `json:"objects,omitempty"`
	Handles         []string            `json:"handles,omitempty"`
	CallbackInputs  map[string]string   `json:"callback_inputs,omitempty"`
	UnwrapAny       bool                `json:"unwrap_any,omitempty"`
	Unwrap          string              `json:"unwrap,omitempty"`
	Adapters        []string            `json:"adapters,omitempty"`
	Sources         []string            `json:"sources,omitempty"`
	SourceFiles     []string            `json:"source_files,omitempty"`
	NativeArgs      []string            `json:"native_args,omitempty"`
	Effects         map[string]string   `json:"intrinsics,omitempty"` // exported name to explicit effect
}

// Object selects receiver methods. The default receiver is a live host
// handle. Value selects a struct with value semantics instead. Resolve
// optionally names a local Go function that maps a handle to a receiver.
type Object struct {
	Storage           *Storage          `json:"storage,omitempty"`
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

// Storage configures a script type shared by one or more handle receivers.
// Embed promotes another handle. Shared fields use the owner's handle.
type Storage struct {
	Embed  string            `json:"embed,omitempty"`
	Init   string            `json:"init,omitempty"`
	Shared map[string]string `json:"shared,omitempty"`
	Attach []AttachField     `json:"attach,omitempty"`
}

// AttachField adds a scalar field and a positional XgoAttach argument.
type AttachField struct {
	Name string `json:"name"`
	Type string `json:"type"`
}
