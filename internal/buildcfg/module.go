package buildcfg

import "strings"

// Module keeps the path and optional Go language version from one read.
type Module struct {
	Path, GoVersion string
}

// Version returns the language version for local packages and the two
// package scopes used by a root test driver.
func (m Module) Version(name string) string {
	if m.GoVersion != "" && (name == m.Path || name == m.Path+"_test" || strings.HasPrefix(name, m.Path+"/")) {
		return m.GoVersion
	}
	return ""
}
