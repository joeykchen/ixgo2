package bundle

import (
	"cmp"
	"runtime/debug"
	"strings"
)

// ModuleVersion returns the build version of the module owning a package.
// Nested modules take precedence. Unversioned replacements and unknown
// packages report "(devel)". Pass the result of debug.ReadBuildInfo.
func ModuleVersion(info *debug.BuildInfo, path string) string {
	if info == nil {
		return "(devel)"
	}
	var owner *debug.Module
	consider := func(m *debug.Module) {
		if m != nil && m.Path != "" && (path == m.Path || strings.HasPrefix(path, m.Path+"/")) &&
			(owner == nil || len(m.Path) > len(owner.Path)) {
			owner = m
		}
	}
	consider(&info.Main)
	for _, dep := range info.Deps {
		consider(dep)
	}
	if owner == nil {
		return "(devel)"
	}
	if owner.Replace != nil {
		owner = owner.Replace
	}
	return cmp.Or(owner.Version, "(devel)")
}
