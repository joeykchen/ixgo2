// Package rand provides script-controlled math/rand/v2 sources.
package rand

type Source interface{ Uint64() uint64 }
type Rand struct{ src Source }

func New(src Source) *Rand { return &Rand{src} }

type PCG struct{ state any }

var pcg func(uint64, uint64) any
var step func(any) (any, uint64)

func NewPCG(seed1, seed2 uint64) *PCG   { return &PCG{pcg(seed1, seed2)} }
func (p *PCG) Seed(seed1, seed2 uint64) { p.state = pcg(seed1, seed2) }
func (p *PCG) Uint64() uint64 {
	var n uint64
	p.state, n = step(p.state)
	return n
}

var random func() uint64

type globalSource struct{}

func (globalSource) Uint64() uint64 { return random() }

var global = Rand{globalSource{}}

type intType interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

var reduce func(uint64, uint64) (uint64, bool)

// Draw and retry inside the VM. A user source can suspend, panic or
// require cancellation even when it never produces an acceptable draw.
func bounded[T intType](r *Rand, n T, name string) T {
	if n <= 0 {
		panic("invalid argument to " + name)
	}
	for {
		if v, ok := reduce(r.src.Uint64(), uint64(n)); ok {
			return T(v)
		}
	}
}

func N[T intType](n T) T                { return bounded(&global, n, "N") }
func (r *Rand) Uint64N(n uint64) uint64 { return bounded(r, n, "Uint64N") }
func (r *Rand) Uint32N(n uint32) uint32 { return bounded(r, n, "Uint32N") }
func (r *Rand) UintN(n uint) uint       { return bounded(r, n, "UintN") }
func (r *Rand) Int64N(n int64) int64    { return bounded(r, n, "Int64N") }
func (r *Rand) Int32N(n int32) int32    { return bounded(r, n, "Int32N") }
func (r *Rand) IntN(n int) int          { return bounded(r, n, "IntN") }

func (r *Rand) Uint64() uint64   { return r.src.Uint64() }
func (r *Rand) Uint32() uint32   { return uint32(r.Uint64() >> 32) }
func (r *Rand) Uint() uint       { return uint(r.Uint64()) }
func (r *Rand) Int64() int64     { return int64(r.Uint64() & (1<<63 - 1)) }
func (r *Rand) Int32() int32     { return int32(r.Uint64() >> 33) }
func (r *Rand) Int() int         { return int(r.Uint() & (^uint(0) >> 1)) }
func (r *Rand) Float64() float64 { return float64(r.Uint64()&(1<<53-1)) / (1 << 53) }
func (r *Rand) Float32() float32 { return float32(r.Uint32()&(1<<24-1)) / (1 << 24) }

func Uint64N(n uint64) uint64 { return global.Uint64N(n) }
func Uint32N(n uint32) uint32 { return global.Uint32N(n) }
func UintN(n uint) uint       { return global.UintN(n) }
func Int64N(n int64) int64    { return global.Int64N(n) }
func Int32N(n int32) int32    { return global.Int32N(n) }
func IntN(n int) int          { return global.IntN(n) }
func Uint64() uint64          { return global.Uint64() }
func Uint32() uint32          { return global.Uint32() }
func Uint() uint              { return global.Uint() }
func Int64() int64            { return global.Int64() }
func Int32() int32            { return global.Int32() }
func Int() int                { return global.Int() }
func Float64() float64        { return global.Float64() }
func Float32() float32        { return global.Float32() }
