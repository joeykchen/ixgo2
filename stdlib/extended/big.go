package extended

import "math/big"

// A nil handle represents a zero value until the first mutation.
func bigValue[T big.Float | big.Rat](handle any) *T {
	if handle == nil {
		return new(T)
	}
	return handle.(*T)
}

func XgoNewRat(a, b int64) any       { return big.NewRat(a, b) }
func XgoRatSign(handle any) int      { return bigValue[big.Rat](handle).Sign() }
func XgoRatString(handle any) string { return bigValue[big.Rat](handle).String() }
func XgoRatText(handle any) string   { return bigValue[big.Rat](handle).RatString() }

func XgoNewFloat(f float64) any { return big.NewFloat(f) }
func XgoSign(handle any) int    { return bigValue[big.Float](handle).Sign() }
func XgoPrec(handle any) uint   { return bigValue[big.Float](handle).Prec() }

func XgoSetPrec(handle any, prec uint) any {
	// SetRat allocates native storage proportional to the precision.
	const maxPrec = 1 << 22 // bits
	if prec > maxPrec {
		panic("big.Float: precision exceeds limit")
	}
	return bigValue[big.Float](handle).SetPrec(prec)
}

func XgoSetRat(handle, rat any) any {
	return bigValue[big.Float](handle).SetRat(bigValue[big.Rat](rat))
}

func XgoFloat64(handle any) (float64, int8) {
	f, a := bigValue[big.Float](handle).Float64()
	return f, int8(a)
}
