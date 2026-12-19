// Package sql provides nullable values without opening database connections.
package sql

import (
	"database/sql/driver"

	"github.com/joeykchen/ixgo2/stdlib/sql/internal/convert"
)

type Scanner interface{ Scan(any) error }

type Null[T any] struct {
	V     T
	Valid bool
}

func (n *Null[T]) Scan(src any) error {
	var zero T
	if src == nil {
		n.V = zero
		n.Valid = false
		return nil
	}
	var err error
	// Calls into script methods stay inside the resumable VM.
	if dest, ok := any(&n.V).(Scanner); ok {
		err = dest.Scan(src)
	} else {
		var v any
		v, err = convert.Scan(any(zero), src)
		if err == nil {
			n.V = v.(T)
		}
	}
	n.Valid = err == nil || convert.ValidOnError()
	return err
}

func (n Null[T]) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	v := any(n.V)
	if valuer, ok := v.(driver.Valuer); ok {
		var err error
		v, err = valuer.Value()
		if err != nil {
			return v, err
		}
	}
	return convert.Parameter(v)
}

// NullString uses the same conversion and version-specific validity rules
// as Null[string], with the historical String field.
type NullString struct {
	String string
	Valid  bool
}

func (n *NullString) Scan(src any) error {
	v := Null[string]{V: n.String}
	err := v.Scan(src)
	n.String, n.Valid = v.V, v.Valid
	return err
}

func (n NullString) Value() (driver.Value, error) {
	return Null[string]{V: n.String, Valid: n.Valid}.Value()
}
