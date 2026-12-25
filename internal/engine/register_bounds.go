package engine

func validRegister(index, n int) bool {
	return index >= 0 && index < n
}

func validRegisterRange(index, width, n int) bool {
	return index >= 0 && width >= 0 && index <= n-width
}

func validRegisterSet(n int, regs ...Reg) bool {
	for _, reg := range regs {
		if !validRegister(int(reg), n) {
			return false
		}
	}
	return true
}
