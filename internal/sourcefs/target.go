package sourcefs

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

// Resolve returns a complete platform or rejects an unsupported pair.
func (t Target) Resolve() (Target, error) {
	host := Target{runtime.GOOS, runtime.GOARCH}
	if t == (Target{}) || t == host {
		return host, nil
	}
	pair := t.GOOS + "/" + t.GOARCH + "\n"
	for platform := range strings.Lines(platforms) {
		if platform == pair {
			return t, nil
		}
	}
	return Target{}, fmt.Errorf("unsupported target GOOS=%q GOARCH=%q", t.GOOS, t.GOARCH)
}

// Output of go tool dist list. No external tool is required at compile time.
const platforms = `aix/ppc64
android/386
android/amd64
android/arm
android/arm64
darwin/amd64
darwin/arm64
dragonfly/amd64
freebsd/386
freebsd/amd64
freebsd/arm
freebsd/arm64
illumos/amd64
ios/amd64
ios/arm64
js/wasm
linux/386
linux/amd64
linux/arm
linux/arm64
linux/loong64
linux/mips
linux/mips64
linux/mips64le
linux/mipsle
linux/ppc64
linux/ppc64le
linux/riscv64
linux/s390x
netbsd/386
netbsd/amd64
netbsd/arm
netbsd/arm64
openbsd/386
openbsd/amd64
openbsd/arm
openbsd/arm64
openbsd/ppc64
openbsd/riscv64
plan9/386
plan9/amd64
plan9/arm
solaris/amd64
wasip1/wasm
windows/386
windows/amd64
windows/arm64
`
