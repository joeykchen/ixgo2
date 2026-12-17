package vm

type Kind uint8

// Keep the kind tags used in serialized literal tables.
const (
	IntKind   Kind = 1
	FloatKind Kind = 4
	TextKind  Kind = 5
	BoolKind  Kind = 6
)

type Value struct {
	Kind Kind
	B    bool
	I    int
	F    float64

	Text string
	X    any
}

func Integer(i int) Value    { return Value{Kind: IntKind, I: i} }
func Number(f float64) Value { return Value{Kind: FloatKind, F: f} }
func Str(s string) Value     { return Value{Kind: TextKind, Text: s} }
func Boolean(b bool) Value   { return Value{Kind: BoolKind, B: b} }

// Avoid a full register copy on scalar updates. Clear inactive references
// when a temporary changes kind, keeping host-visible values canonical.
func (v *Value) putInt(x int) {
	if v.Kind != IntKind || v.X != nil {
		*v = Integer(x)
		return
	}
	v.I = x
}
func (v *Value) putBool(x bool) {
	if v.Kind != BoolKind || v.X != nil {
		*v = Boolean(x)
		return
	}
	v.B = x
}
func (v *Value) putFloat(x float64) {
	if v.Kind != FloatKind || v.X != nil {
		*v = Number(x)
		return
	}
	v.F = x
}
