package compiler

import "testing"

func TestGenericArrayRangeEvaluation(t *testing.T) {
	const src = `
	import "unsafe"
	type Pair [2]int
	func caught(n *int) {
		if recover() != nil { *n = -1 }
	}
	func indices[T ~[2]int](p *T) (n int) {
		defer caught(&n)
		for i := range *p { n += i }
		return
	}
	func indirect[T ~*[2]int](s []T) (n int) {
		defer caught(&n)
		for range s[0] { n++ }
		return
	}
	func fixed[T any](p *[2]T) (n int) {
		for i := range *p { n += i }
		return
	}
	func index[T any](s [][2]int, t T) (n int) {
		defer caught(&n)
		for range s[unsafe.Sizeof(t)] { n++ }
		return
	}
	func run() int {
		if indices[Pair](nil) != -1 { panic("skipped nil dereference") }
		if indices(&[2]int{}) != 1 { panic("array indices") }
		if indirect[*[2]int](nil) != -1 { panic("skipped bounds check") }
		if indirect([]*[2]int{nil}) != 2 { panic("dereferenced array pointer") }
		if index(nil, 0) != -1 { panic("folded generic Sizeof") }
		return fixed[int](nil) // [2]T has constant length for every T.
	}`
	checkStatementResult(t, src, 1)
}
