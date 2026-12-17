//go:build contracts

package host

import "reflect"

type Point struct{ X int }
type ID int
type Counter interface{ Value() int }

func (p *Point) Value() int                  { return p.X }
func New(x int) *Point                       { return &Point{x} }
func Bump(p *Point) *Point                   { p.X++; return p }
func Take(p Point) int                       { return p.X }
func Size(p Counter) int                     { return p.Value() }
func CallPoint(cb func(Point) int) int       { return cb(Point{42}) }
func CallMap(cb func(map[string]int)) int    { m := map[string]int{"x": 40}; cb(m); return m["x"] }
func CallPtr(cb func(*int)) int              { x := 40; cb(&x); return x }
func CallMut(x *int, cb func() int) int      { *x += 2; return cb() }
func CallNested(cb func() func(int) int) int { return cb()(40) }
func CallFunc(x int) func(int) int           { return func(y int) int { return x + y } }
func Alias(x *int) *int                      { return x }
func ByID(x ID) int                          { return int(x) }
func UseMap(m map[string]any) int            { m["x"] = 42; return m["x"].(int) }
func Echo(m map[string]int) map[string]int   { m["x"]++; return m }
func Check(p any) int {
	if _, ok := p.(Point); ok {
		return 42
	}
	return 0
}
func CheckID(p any) int {
	if _, ok := p.(ID); ok {
		return 42
	}
	return 0
}
func CheckIDs(p []any) int {
	if _, ok := p[0].(ID); ok {
		return 42
	}
	return 0
}
func UseMethod(p any) int {
	if obj, ok := p.(Counter); ok {
		return obj.Value()
	}
	return 0
}

var G int64

type Plain struct{ X int }

func CheckPlain(p any) int {
	if _, ok := p.(Plain); ok {
		return 42
	}
	return 0
}
func EchoAny(p any) any { return p }
func SetBoth(record, field any) int {
	v := reflect.ValueOf(record).Elem().Field(0)
	p := field.(*int)
	v.SetInt(41)
	*p += 1
	return int(v.Int())
}
func SetSame(p, q any) int          { *p.(*int) = 41; *q.(*int)++; return *p.(*int) }
func SetAnyTyped(p any, q *int) int { *p.(*int) = 41; *q++; return *p.(*int) }
func CheckArray(p any) int {
	if _, ok := p.([1]ID); ok {
		return 42
	}
	return 0
}
func CheckSlice(p any) int {
	if _, ok := p.([]ID); ok {
		return 42
	}
	return 0
}
func CheckIDsMap(p any) int {
	if _, ok := p.(map[string]ID); ok {
		return 42
	}
	return 0
}

func SetSameReflect(a, b any) int64 { return int64(SetSame(a, b)) }
func CheckPtrs(a, b any) int {
	p, ok := a.(*int)
	if !ok {
		return 0
	}
	q, ok := b.(*int)
	if !ok || p != q {
		return 0
	}
	*p += 2
	return *q
}
func CheckPtrs64(a, b any) int64 { return int64(CheckPtrs(a, b)) }
func CheckIDAny(a, b any) int    { return CheckID(a) }
func CheckID64(a, b any) int64   { return int64(CheckID(a)) }

func Overlap(x, y any) int {
	a, b := x.([]ID), y.([]ID)
	if len(a) != 1 || cap(a) != 2 || len(b) != 2 || cap(b) != 3 {
		return -1
	}
	if &a[0] != &b[1] {
		return -2
	}
	a[0] = 39
	a = append(a, 2)
	return int(b[1] + b[:3][2])
}
func Overlap64(x, y any) int64 { return int64(Overlap(x, y)) }
func Chain(x, y, z any) int {
	a, b, c := x.([]Point), y.([]Point), z.([]Point)
	if cap(a) != 2 || cap(b) != 2 || cap(c) != 2 {
		return -1
	}
	if &a[1] != &b[0] || &b[1] != &c[0] {
		return -2
	}
	b[1].X = a[1].X + 1
	return c[0].X
}
func Empty(x, y any) int {
	a, b := x.([]ID), y.([]ID)
	if a == nil || len(a) != 0 || cap(a) != 2 {
		return -1
	}
	a = append(a, b[0]+1)
	return int(b[1])
}
func Boxed(x, y any) int {
	a, b := x.([]any), y.([]any)
	if &a[0] != &b[1] {
		return -2
	}
	a[0] = b[0].(ID) + 1
	return int(b[1].(ID))
}
func Callback(x, y any, cb func() int) int {
	a, b := x.([]ID), y.([]ID)
	a[0] = 40
	if cb() != 41 {
		return -1
	}
	return int(b[1] + 1)
}
func Recut(x any) {
	s := x.(*[]ID)
	*s = (*s)[1:2:2]
}
func Pair(x any) int {
	s := x.(struct{ A, B []ID })
	s.A[0]++
	return int(s.B[1])
}
