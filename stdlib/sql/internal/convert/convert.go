// Package convert delegates scalar conversion to the host standard library.
package convert

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"reflect"
)

// Go 1.27 changed Null.Scan to clear Valid on conversion failure.
// Ask the host once so pre-release and backported toolchains match too.
var validOnError = func() bool {
	var n sql.Null[bool]
	_ = n.Scan("invalid")
	return n.Valid
}()

func ValidOnError() bool { return validOnError }

func scan[T any](src any) (any, error) {
	var n sql.Null[T]
	err := n.Scan(src)
	return n.V, err
}

// The script passes the zero value of T, including nil for any. Selecting
// the concrete Scanner preserves range errors and byte-slice copy semantics.
var targets = map[reflect.Type]func(any) (any, error){
	nil:                           scan[any],
	reflect.TypeFor[string]():     scan[string],
	reflect.TypeFor[[]byte]():     scan[[]byte],
	reflect.TypeFor[bool]():       scan[bool],
	reflect.TypeFor[float64]():    scan[float64],
	reflect.TypeFor[float32]():    scan[float32],
	reflect.TypeFor[int]():        scan[int],
	reflect.TypeFor[int8]():       scan[int8],
	reflect.TypeFor[int16]():      scan[int16],
	reflect.TypeFor[int32]():      scan[int32],
	reflect.TypeFor[int64]():      scan[int64],
	reflect.TypeFor[uint]():       scan[uint],
	reflect.TypeFor[uint8]():      scan[uint8],
	reflect.TypeFor[uint16]():     scan[uint16],
	reflect.TypeFor[uint32]():     scan[uint32],
	reflect.TypeFor[uint64]():     scan[uint64],
	reflect.TypeFor[uintptr]():    scan[uintptr],
	reflect.TypeFor[complex64]():  scan[complex64],
	reflect.TypeFor[complex128](): scan[complex128],
}

func Scan(zero, src any) (any, error) {
	fn := targets[reflect.TypeOf(zero)]
	if fn == nil {
		return nil, fmt.Errorf("sql: unsupported scan destination %T", zero)
	}
	return fn(src)
}

func Parameter(v any) (any, error) {
	return driver.DefaultParameterConverter.ConvertValue(v)
}
