package buildcfg

import (
	"errors"
	"io/fs"
	"strings"
)

// IsModuleDir reports whether a child directory starts a separate module.
// Imports and go:embed use the same boundary without parsing the child file.
func IsModuleDir(root fs.FS, dir string) (bool, error) {
	info, err := fs.Stat(root, dir+"/go.mod")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular(), err
}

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
