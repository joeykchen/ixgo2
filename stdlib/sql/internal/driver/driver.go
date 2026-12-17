// Package driver declares the value boundary used by script SQL types.
package driver

type Value any
type Valuer interface {
	Value() (Value, error)
}
