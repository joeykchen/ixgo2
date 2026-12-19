// Package crypto supplies optional HKDF and PBKDF2 bindings for Go scripts
// with SHA-224 or SHA-256 constructors. Script factories share the instruction
// budget. Each native operation between callbacks runs synchronously.
package crypto

import (
	_ "embed"

	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/crypto/internal/bridge"
)

//go:embed internal/digest/digest.go
var digest string

//go:embed internal/hash/hash.go
var hash string

//go:embed internal/sha256/sha256.go
var sha256 string

//go:embed internal/hkdf/hkdf.go
var hkdf string

//go:embed internal/pbkdf2/pbkdf2.go
var pbkdf2 string

// Bindings returns fresh packages and host functions for compilation
// and bytecode loading.
func Bindings() x.Bindings {
	const prefix = "github.com/joeykchen/ixgo2/stdlib/crypto/internal/"
	const host = prefix + "bridge."
	return x.Bindings{
		"hash":             x.SourcePackage{"hash.go": hash},
		"crypto/sha256":    x.SourcePackage{"sha256.go": sha256},
		"crypto/hkdf":      x.SourcePackage{"hkdf.go": hkdf},
		"crypto/pbkdf2":    x.SourcePackage{"pbkdf2.go": pbkdf2},
		prefix + "digest":  x.SourcePackage{"digest.go": digest},
		host + "New":       bridge.New,
		host + "Write":     bridge.Write,
		host + "Sum":       bridge.Sum,
		host + "Reset":     bridge.Reset,
		host + "Size":      bridge.Size,
		host + "BlockSize": bridge.BlockSize,
		host + "Extract":   bridge.Extract,
		host + "Expand":    bridge.Expand,
		host + "Key":       bridge.Key,
		host + "PBKDF2":    bridge.PBKDF2,
	}
}
