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

// prepareScalar avoids a full register copy on scalar updates. Clear inactive
// references when a temporary changes kind, keeping host-visible values canonical.
func (v *Value) prepareScalar(kind Kind) bool {
	if v.Kind == kind && v.X == nil {
		return false
	}
	*v = Value{Kind: kind}
	return true
}

func (v *Value) PutInt(x int) {
	if v.prepareScalar(IntKind) {
		v.I = x
		return
	}
	v.I = x
}

func (v *Value) PutBool(x bool) {
	if v.prepareScalar(BoolKind) {
		v.B = x
		return
	}
	v.B = x
}

func (v *Value) PutFloat(x float64) {
	if v.prepareScalar(FloatKind) {
		v.F = x
		return
	}
	v.F = x
}
