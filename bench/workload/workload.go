// Package workload holds the identical inputs and reference results for both engines.
package workload

const N = 1024

// Each workload sums the first n odd numbers. Maps are populated once on
// warmup and reused across timed calls with the same input.
var Composites = [...]struct{ Name, Source string }{
	{"scalarMap", `package main
var m map[int]int
func Frame(n int) float64 {
	if len(m)!=n {
		m=make(map[int]int,n)
		for i:=0; i<n; i++ { m[i]=i+1 }
	}
	s:=0
	for k,v:=range m { s+=k+v }
	return float64(s)
}`},
	{"sliceMap", `package main
var m map[int][]int
func Frame(n int) float64 {
	if len(m)!=n {
		m=make(map[int][]int,n)
		for i:=0; i<n; i++ { m[i]=[]int{i+1} }
	}
	s:=0
	for k,v:=range m { s+=k+v[0] }
	return float64(s)
}`},
	{"records", `package main
type Point struct{ X,Y float64 }
func Frame(n int) float64 {
	var a,b [16]Point
	s:=0
	for i:=0; i<n; i++ { if a==b { s+=2*i+1 } }
	return float64(s)
}`},
	{"arrayView", `package main
type Row struct{ Data [16]int }
func Frame(n int) float64 {
	var a,b Row
	view:=a.Data[:]
	view[2]=n
	b.Data[2]=n
	s:=0
	for i:=0; i<n; i++ { if a==b { s+=2*i+1 } }
	return float64(s)
}`},
}

// Bindings supplies the mock host used by Host and Tick.
func Bindings() map[string]any {
	return map[string]any{"sprite.Move": Move, "sprite.SetXYpos": SetXYpos}
}

const Numeric = `package main
func Frame(n int) float64 {
 x, vx, total := 1.0, 3.25, 0.0
 for i := 0; i < n; i++ { x += vx; if x > 240.0 || x < -240.0 { vx = -vx }; total += x }
 return total
}
`

const Host = `package main
import "sprite"
func Frame(n int) float64 {
 total := 0.0
 for i := 0; i < n; i++ { total += sprite.Move(1.25, 2.5) }
 return total
}
`

func Move(x, y float64) float64 { return x + y }

func WantHost(n int) float64 { return float64(n) * Move(1.25, 2.5) }

func WantNumeric(n int) float64 {
	x, vx, total := 1.0, 3.25, 0.0
	for i := 0; i < n; i++ {
		x += vx
		if x > 240.0 || x < -240.0 {
			vx = -vx
		}
		total += x
	}
	return total
}

// Tick is one invocation per frame with persistent state and a host update.
// The mock records position without modeling any engine or drawing overhead.
const Tick = `package main
import "sprite"
var x, y = 0.0, 0.0
var vx, vy = 3.25, -2.0
func Frame(dt int) float64 {
    x += vx * float64(dt)
    y += vy * float64(dt)
    if x > 240 || x < -240 { vx = -vx }
    if y > 160 || y < -160 { vy = -vy }
    sprite.SetXYpos(x, y)
    return x + y
}`

var LastX, LastY float64

func SetXYpos(x, y float64) { LastX, LastY = x, y }

// Motion is a native reference evaluated once per measured step in BOTH tests.
type Motion struct{ X, Y, VX, VY float64 }

func NewMotion() Motion { return Motion{VX: 3.25, VY: -2} }
func (m *Motion) Check(sum float64) bool {
	m.X += m.VX
	m.Y += m.VY
	if m.X > 240 || m.X < -240 {
		m.VX = -m.VX
	}
	if m.Y > 160 || m.Y < -160 {
		m.VY = -m.VY
	}
	return m.X == LastX && m.Y == LastY && m.X+m.Y == sum
}
