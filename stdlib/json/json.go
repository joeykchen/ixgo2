//go:build go1.27

// Package json binds JSON text formatting and top-level JSON v2 codecs.
// Registered callbacks and I/O run in the script VM. Native data conversion
// follows the same field and pointer rules as ixgo2.CallFrame.WithNative.
package json

import (
	_ "embed"

	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/json/internal/bridge"
)

//go:embed internal/options/options.go
var options string

//go:embed internal/jsontext/text.go
var text string

//go:embed internal/jsontext/stream.go
var stream string

//go:embed internal/v2/_json.go
var v2 string

// Bindings returns fresh script packages and host functions for compilation
// and bytecode loading.
func Bindings() x.Bindings {
	const prefix = "github.com/joeykchen/ixgo2/stdlib/json/internal/"
	const host = prefix + "bridge."
	return x.Bindings{
		"encoding/json/jsontext": x.SourcePackage{"text.go": text, "stream.go": stream},
		"encoding/json/v2":       x.SourcePackage{"json.go": v2},
		prefix + "options":       x.SourcePackage{"options.go": options},
		host + "Index":           bridge.Index,
		host + "Token":           bridge.Token,
		host + "Read":            bridge.Read,
		host + "Write":           bridge.Write,
		host + "NewEncoder":      bridge.NewEncoder,
		host + "NewDecoder":      bridge.NewDecoder,
		host + "Marshal":         bridge.Marshal,
		host + "Unmarshal":       bridge.Unmarshal,
		host + "Quote":           bridge.Quote,
		host + "Unquote":         bridge.Unquote,
		host + "Format":          bridge.Format,
		host + "Option":          bridge.Option,
	}
}
