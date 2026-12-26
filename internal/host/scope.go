package host

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Fingerprint hashes file names and contents in lexical order. Lengths
// separate adjacent fields, even for empty files or arbitrary source bytes.
func Fingerprint(files map[string]string) string {
	if len(files) == 0 {
		return ""
	}
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(files[name]))
		h.Write([]byte(files[name]))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ScopeDefaults snapshots the packages and bindings shared by a set of
// scoped exits. P, F and M identify the engine's source, fingerprint and
// direct method types in the binding table.
type ScopeDefaults[P ~map[string]string, F ~string, M any] struct {
	packages map[string]scopeSource
	required map[string]any
}

type scopeSource struct {
	files map[string]string
	id    string
}

// Init captures the dependencies shared by all rules in this set.
func (d *ScopeDefaults[P, F, M]) Init(bindings map[string]any, dependencies []string) {
	d.packages = make(map[string]scopeSource)
	d.required = make(map[string]any, len(dependencies))
	for _, name := range dependencies {
		name = MethodName(name)
		d.Capture(bindings, name)
		d.required[name] = bindings[name]
	}
}

// Capture saves a package once, including when its source is absent.
func (d *ScopeDefaults[P, F, M]) Capture(bindings map[string]any, name string) (path, id string) {
	if _, ok := bindings[name].(M); ok {
		path, _ = SplitMethod(name)
	} else if i := strings.LastIndexByte(name, '.'); i > 0 {
		path = name[:i]
	}
	if s, seen := d.packages[path]; seen || path == "" {
		return path, s.id
	}
	files, _ := bindings[path].(P)
	fingerprint, _ := bindings[path].(F)
	id = string(fingerprint)
	if files != nil {
		id = Fingerprint(files)
	}
	d.packages[path] = scopeSource{maps.Clone(files), id}
	return path, id
}

// Compare the saved files directly on repeated source compilations.
// A fingerprint alone can only stand in for files when loading an image.
func (d *ScopeDefaults[P, F, M]) Matches(b map[string]any, patches map[string]P, loading bool, same func(any, any) bool) bool {
	for path, want := range d.packages {
		if _, patched := patches[path]; patched {
			return false
		}
		if !matchesSource[P, F](b, path, want, loading) {
			return false
		}
	}
	for name, v := range d.required {
		if !same(v, b[name]) {
			return false
		}
	}
	return true
}

func matchesSource[P ~map[string]string, F ~string](bindings map[string]any, path string, want scopeSource, loading bool) bool {
	if id, ok := bindings[path].(F); ok {
		return loading && string(id) == want.id
	}
	files, _ := bindings[path].(P)
	if want.files != nil {
		return maps.Equal(want.files, files)
	}
	return Fingerprint(files) == want.id
}

// Digest identifies a script rule. Function identities are process-local
// and checked separately against the current bindings.
func (d *ScopeDefaults[P, F, M]) Digest(scope, exit string, code int, method, valid, unconditional bool) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %d %t %t %t", scope, exit, code, method, valid, unconditional)
	for _, path := range slices.Sorted(maps.Keys(d.packages)) {
		fmt.Fprintf(h, " %q=%q", path, d.packages[path].id)
	}
	for _, name := range slices.Sorted(maps.Keys(d.required)) {
		fmt.Fprintf(h, " +%q", name)
	}
	return string(h.Sum(nil))
}

// ScopeNames reserves a shared namespace. An invalid value marks an exit,
// distinct from the typed nil invoker of a script scope.
type ScopeNames map[string]reflect.Value

func (names ScopeNames) Add(scope, exit string, invoke func(func())) error {
	prev, seen := names[scope]
	_, used := names[exit]
	if scope == "" || exit == "" || scope == exit || used || seen && !prev.IsValid() {
		return fmt.Errorf("invalid or duplicate scoped exit %q / %q", scope, exit)
	}
	fn := reflect.ValueOf(invoke)
	if seen && prev != fn {
		return fmt.Errorf("conflicting scoped exit invokers for %q", scope)
	}
	names[scope], names[exit] = fn, reflect.Value{}
	return nil
}
