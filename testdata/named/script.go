package named

type A int
type B int
type Alias = int

const one A = 1

func Constant(n int) bool {
	var i any = one
	return i == 1
}

func Variable(n int) bool {
	var a A = 1
	var i any = a
	return i == 1
}

func Parameter(n int) bool { return boxA(1) }
func boxA(a A) bool {
	var i any = a
	return i == 1
}

func Reverse(n int) bool {
	var a A = 1
	var i any = 1
	return !(a != i)
}

func Distinct(n int) bool {
	var a A = 1
	var b B = 1
	var i any = a
	var j any = b
	return i == j
}

func Switch(n int) int {
	var a A = 1
	var i any = a
	switch i {
	case 1:
		return 3
	case a:
		return 4
	}
	return 5
}

func AliasParameter(n Alias) bool {
	var i any = n
	return i == int(n)
}

func Same(n int) bool {
	var a A = 1
	var i any = a
	var j any = one
	return i == j
}

func Original(n int) bool {
	var a A = 1
	var i any = a
	return i == a
}
