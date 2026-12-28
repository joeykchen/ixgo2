// Package buildcfg describes the target and module shared by compilers and source loaders.
package buildcfg

import (
	"fmt"
	"runtime"
	"strings"
)

// Target selects Go files and the values of runtime.GOOS and runtime.GOARCH.
// Its zero value is the platform on which the compiler itself is running.
// The script ABI and integer sizes are independent of the chosen target.
type Target struct {
	GOOS, GOARCH string
}

// ParseTarget checks an explicit GOOS/GOARCH pair. Preserve an empty
// selection so the source tree or host can supply its own default.
func ParseTarget(name string) (Target, error) {
	if name == "" {
		return Target{}, nil
	}
	os, arch, _ := strings.Cut(name, "/")
	if os == "" || arch == "" {
		return Target{}, fmt.Errorf("ixgo2: invalid target %q, want GOOS/GOARCH", name)
	}
	return (Target{GOOS: os, GOARCH: arch}).Resolve()
}

// Resolve returns a complete platform or rejects an unsupported pair.
func (t Target) Resolve() (Target, error) {
	target, _, err := ResolveTarget(t)
	return target, err
}

// ResolveTarget returns the platform and its baseline architecture tags.
// Source loaders keep the toolchain's own tags on the host architecture.
func ResolveTarget(t Target) (Target, string, error) {
	host := Target{runtime.GOOS, runtime.GOARCH}
	if t == (Target{}) {
		t = host
	}
	tags, ok := features(t)
	if !ok && t != host {
		return Target{}, "", fmt.Errorf("unsupported target GOOS=%q GOARCH=%q", t.GOOS, t.GOARCH)
	}
	return t, tags, nil
}

// Baseline architecture tags for targets in Go 1.26's `go tool dist list`.
func features(t Target) (string, bool) {
	switch t.GOOS + "/" + t.GOARCH {
	case "linux/loong64", "linux/s390x":
		return "", true
	case "android/386", "freebsd/386", "linux/386", "netbsd/386", "openbsd/386",
		"plan9/386", "windows/386":
		return "386.sse2", true
	case "android/amd64", "darwin/amd64", "dragonfly/amd64", "freebsd/amd64", "illumos/amd64",
		"ios/amd64", "linux/amd64", "netbsd/amd64", "openbsd/amd64", "plan9/amd64",
		"solaris/amd64", "windows/amd64":
		return "amd64.v1", true
	case "android/arm", "freebsd/arm", "linux/arm", "netbsd/arm", "openbsd/arm",
		"plan9/arm":
		return "arm.5 arm.6 arm.7", true
	case "android/arm64", "darwin/arm64", "freebsd/arm64", "ios/arm64", "linux/arm64",
		"netbsd/arm64", "openbsd/arm64", "windows/arm64":
		return "arm64.v8.0", true
	case "linux/mips":
		return "mips.hardfloat", true
	case "linux/mips64":
		return "mips64.hardfloat", true
	case "linux/mips64le":
		return "mips64le.hardfloat", true
	case "linux/mipsle":
		return "mipsle.hardfloat", true
	case "aix/ppc64", "linux/ppc64", "openbsd/ppc64":
		return "ppc64.power8", true
	case "linux/ppc64le":
		return "ppc64le.power8", true
	case "linux/riscv64", "openbsd/riscv64":
		return "riscv64.rva20u64", true
	case "js/wasm", "wasip1/wasm":
		return "wasm.satconv wasm.signext", true
	}
	return "", false
}
