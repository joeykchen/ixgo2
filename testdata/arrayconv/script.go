package arrayconv

type Pair [2]int
type Numbers []int
type Embedded struct{ Pair }

func (p *Pair) Self() *Pair { return p }
func (p Pair) First() int   { return p[0] }
func Share() []int          { return global[:] }
func Reset() Pair           { return Pair{10, 11} }

type Row struct{ P Pair }
type Table struct{ Row }

var global Pair
var table Table

func input(a Pair) []int {
	s := a[:]
	s[0]++
	return s
}

func Exercise(n int) []int {
	s := make(Numbers, 4, 7)
	s[1], s[2] = n, n+1
	a := Pair(s[1:])
	p := (*Pair)(s[1:])
	p[1]++
	s[1]++
	independent := *p
	v := p[:]
	*p = Pair{3, 4}
	v[0]++
	old := a[:]
	c := a
	a = Pair{7, 8}
	old[0]++
	element := &a[0]
	*element++
	if p != (*Pair)(v) || p != &*p || &a != (*Pair)(old) || &old[0] != element || &p[1] != &s[2] {
		panic("address mismatch")
	}
	global = a
	g := global[1:2:2]
	global = Pair{n, n + 2}
	g[0]++
	table = Table{Row{global}}
	t := table.P[:]
	before := table
	addr := &table.P
	table = Table{Row{Pair{9, 10}}}
	table.P[0]++
	t[1]++
	if addr != (*Pair)(t) || addr != &table.P {
		panic("field detached")
	}
	embed := Embedded{a}
	q := embed.Self()
	alias := embed.Pair[:]
	alias[0]++
	if q != (*Pair)(alias) || q != &embed.Pair || q.First() != alias[0] {
		panic("promoted pointer mismatch")
	}
	local := input(a)
	return []int{s[1], s[2], independent[0], independent[1], len(v), cap(v), c[0], old[0], a[0], global[1], g[0], cap(g), before.P[0], t[0], table.P[1], local[0]}
}

func Empty() bool {
	var nils []int
	a := [0]int(nils)
	empty := []int{}
	p := (*[0]int)(empty)
	return (*[0]int)(nils) == nil && a[:] != nil && p != nil && p[:] != nil && len(p) == 0 && cap(p) == 0
}

func Bounds(n int) (msg string) {
	defer func() {
		if x := recover(); x != nil {
			msg = x.(error).Error()
		}
	}()
	s := make([]int, 1, 3)
	switch n {
	case 0:
		_ = Pair(s)
	case 1:
		_ = (*Pair)(s)
	case 2:
		var p *Pair
		_ = p[:]
	case 3:
		var a Pair
		_ = a[:n]
	case 4:
		var p *Pair
		_ = p[n]
	case 5:
		var p Pair
		_ = p[:2:n]
	case 6:
		var p Pair
		_ = p[-n:]
	case 7:
		var p Pair
		_ = p[:uint64(^uint64(0)-uint64(n))]
	case 8:
		var p *Pair
		_ = p[:n]
	}
	return ""
}
