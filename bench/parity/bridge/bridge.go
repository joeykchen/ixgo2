// Package bridge supplies the same functions to native Go and both interpreters.
package bridge

func Add(a, b int) int          { return a + b }
func Add3(a, b, c int) int      { return a + b + c }
func Pair(n int) (int, int)     { return n, n + 1 }
func Read(n int) (int, error)   { return n + 1, nil }
func Apply(f func(int) int) int { f(1); return f(2) }
func Variadic(xs ...int) int {
	v := 0
	for _, x := range xs {
		v += x
	}
	return v
}
func Lookup(m map[string]int) int { return m["x"] }
