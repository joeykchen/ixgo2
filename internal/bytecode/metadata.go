package bytecode

import (
	"fmt"
	"go/constant"
	"go/token"
	"io/fs"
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

// CallbackIDs restores the signature index. IDs are positive and a
// signature can appear only once, independent of its position in the table.
func CallbackIDs(rows []Entry[int]) (map[string]int, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.Key == "" || row.Value <= 0 || ids[row.Key] != 0 {
			return nil, fmt.Errorf("ixgo2: invalid callback signature")
		}
		ids[row.Key] = row.Value
	}
	return ids, nil
}

// EmbeddedFiles decodes a strictly ordered list of relative file paths.
// The directory index is derived by the owner of the file tree.
func EmbeddedFiles(rows []Entry[string]) (map[string]string, error) {
	files := make(map[string]string, len(rows))
	prev := ""
	for _, row := range rows {
		if row.Key <= prev || row.Key == "." || !fs.ValidPath(row.Key) {
			return nil, fmt.Errorf("ixgo2: invalid embedded path %q", row.Key)
		}
		files[row.Key] = row.Value
		prev = row.Key
	}
	return files, nil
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
