// Package sql supplies optional database/sql bindings for scripts using
// Null[T]. It handles built-in scalars, []byte, any, and script-defined
// Scanner and driver.Valuer methods. It does not open database connections.
package sql

import (
	_ "embed"

	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/sql/internal/convert"
)

//go:embed internal/sql.go
var source string

//go:embed internal/driver/driver.go
var driverSource string

// Bindings returns fresh source packages and conversion functions for compilation
// and bytecode loading.
func Bindings() x.Bindings {
	const host = "github.com/joeykchen/ixgo2/stdlib/sql/internal/convert."
	return x.Bindings{
		"database/sql":        x.SourcePackage{"sql.go": source},
		"database/sql/driver": x.SourcePackage{"driver.go": driverSource},
		host + "Scan":         convert.Scan,
		host + "Parameter":    convert.Parameter,
		host + "ValidOnError": convert.ValidOnError,
	}
}
