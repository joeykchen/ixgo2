package big

type Accuracy int8

const (
	Below Accuracy = -1
	Exact Accuracy = 0
	Above Accuracy = 1
)

type Rat struct{ native any }

func NewRat(a, b int64) *Rat     { return &Rat{XgoNewRat(a, b)} }
func (x *Rat) Sign() int         { return XgoRatSign(x.native) }
func (x *Rat) String() string    { return XgoRatString(x.native) }
func (x *Rat) RatString() string { return XgoRatText(x.native) }

type Float struct{ native any }

func NewFloat(x float64) *Float { return &Float{XgoNewFloat(x)} }
func (z *Float) Prec() uint     { return XgoPrec(z.native) }
func (z *Float) Sign() int      { return XgoSign(z.native) }

func (z *Float) SetPrec(prec uint) *Float {
	z.native = XgoSetPrec(z.native, prec)
	return z
}

func (z *Float) SetRat(x *Rat) *Float {
	z.native = XgoSetRat(z.native, x.native)
	return z
}

func (z *Float) Float64() (float64, Accuracy) {
	v, a := XgoFloat64(z.native)
	return v, Accuracy(a)
}
