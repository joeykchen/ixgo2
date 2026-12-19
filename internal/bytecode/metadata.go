package bytecode

import (
	"fmt"
	"go/constant"
	"go/token"
	"math/big"
	"slices"
	"strings"
)

// Entry keeps string-keyed tables in a deterministic order.
type Entry[T any] struct {
	Key   string
	Value T
}

func Entries[T any](m map[string]T) []Entry[T] {
	if len(m) == 0 {
		return nil
	}
	rows := make([]Entry[T], 0, len(m))
	for k, v := range m {
		rows = append(rows, Entry[T]{k, v})
	}
	SortEntries(rows)
	return rows
}

func SortEntries[T any](rows []Entry[T]) {
	slices.SortFunc(rows, func(a, b Entry[T]) int { return strings.Compare(a.Key, b.Key) })
}

// Constant stores the exact spelling and kind of each component.
// Both 2 and 2.0 have the exact spelling "2".
type Constant []atom

type atom struct {
	Kind  constant.Kind
	Exact string
}

func EncodeConstant(v constant.Value) Constant {
	part := func(v constant.Value) atom { return atom{v.Kind(), v.ExactString()} }
	if v.Kind() == constant.Complex {
		return Constant{part(constant.Real(v)), part(constant.Imag(v))}
	}
	return Constant{part(v)}
}

func (c Constant) Decode(name string) (constant.Value, error) {
	if len(c) != 1 && len(c) != 2 {
		return nil, fmt.Errorf("ixgo2: invalid components of %q", name)
	}
	var parts [2]constant.Value
	for i, a := range c {
		v := a.value()
		if v.Kind() == constant.Unknown || v.Kind() != a.Kind || v.ExactString() != a.Exact {
			return nil, fmt.Errorf("ixgo2: invalid constant %q", name)
		}
		parts[i] = v
	}
	if len(c) == 1 {
		return parts[0], nil
	}
	if c[0].Kind < constant.Int || c[1].Kind < constant.Int {
		return nil, fmt.Errorf("ixgo2: invalid components of %q", name)
	}
	return constant.BinaryOp(parts[0], token.ADD, constant.MakeImag(parts[1])), nil
}

func (c atom) value() constant.Value {
	switch c.Kind {
	case constant.Bool:
		return constant.MakeBool(c.Exact == "true")
	case constant.String:
		return constant.MakeFromLiteral(c.Exact, token.STRING, 0)
	case constant.Int:
		return constant.MakeFromLiteral(c.Exact, token.INT, 0)
	case constant.Float:
		// Large exponents use hexadecimal p notation. Avoid expanding them
		// into a rational with an enormous numerator or denominator.
		if strings.Contains(c.Exact, "p") {
			return constant.MakeFromLiteral(c.Exact, token.FLOAT, 0)
		}
		if r, ok := new(big.Rat).SetString(c.Exact); ok {
			return constant.Make(r)
		}
	}
	return constant.MakeUnknown()
}
