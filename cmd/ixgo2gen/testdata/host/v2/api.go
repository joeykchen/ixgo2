// Package f uses a version suffix in its import path and a name that
// collides with the generated frame parameter.
package f

type Count = uint16

func Convert(n Count, b []byte, x float32, z complex64, values ...int) (Count, []byte, float32, complex64, int, error) {
	b[0]++
	sum := 0
	for _, v := range values {
		sum += v
	}
	return n + 1, b, x + 1, z + 1, sum, nil
}

func Apply(fn func(n int) int) int { return fn(2) }

func Update(m map[string]int) map[string]int {
	m["x"]++
	return m
}

func Skip(ptr *int) {}

func Copy(a [2]int) [2]int {
	a[0]++
	return a
}

type Handler = func(string, int, error) (string, int, error)

var Saved [2]Handler

func Hold(left, right Handler) {
	Saved[0], Saved[1] = left, right
}

func Visit(cb func()) bool {
	if cb == nil {
		return false
	}
	cb()
	return true
}

func Relay(seed int, cb func(any, ...uint16) ([]uint16, any, error)) bool {
	xs := []uint16{7}
	out, x, err := cb(seed, xs...)
	if len(out) != 1 || out[0] != 8 || xs[0] != 8 || x != seed || err != nil {
		return false
	}
	out, x, err = cb(nil)
	return out == nil && x == nil && err == nil
}

const XGoPackage = true

type Counter struct{ n int }

func (c *Counter) Add__0(n int)    { c.n += n }
func (c *Counter) Add__1(s string) { c.n += len(s) }
func (c *Counter) Read() int {
	if c == nil {
		return -1
	}
	return c.n
}
func (c *Counter) Bytes(b []byte) []byte {
	if b != nil {
		b[0] += byte(c.n)
	}
	return b
}
func (c *Counter) Hidden() {}
