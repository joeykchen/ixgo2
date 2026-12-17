package parity

func Arithmetic(x, y int) int {
	if y != 0 && x/y < 2 {
		return x%y + 3*y
	}
	return x - y*int(0.29*100)
}

func Numeric(x, y int) float64 {
	v := float64(x) / 4.0
	for i := 0; i < 3; i++ {
		v = v*1.5 + float64(y)
	}
	return v
}

func Nested(x, y int) int {
	return add(pair(x, y)) + int(half(float64(Arithmetic(y, x))))
}

func pair(x, y int) (int, int) { return add(y, x), x - y }
func add(x, y int) int         { return x + y }
func half(x float64) float64   { return x * 0.5 }

type A int

func Division(n int) int {
	var a A = 7
	return int(a / 2.0 * 2)
}

func CompareDivision(n int) bool {
	var a A = 7
	return a/2.0 == 3
}
