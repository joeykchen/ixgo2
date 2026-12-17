// Package atomic implements short, indivisible operations for the
// cooperative script scheduler. These values never cross into host threads.
package atomic

type Pointer[T any] struct{ p *T }

func (p *Pointer[T]) Load() *T     { return p.p }
func (p *Pointer[T]) Store(v *T)   { p.p = v }
func (p *Pointer[T]) Swap(v *T) *T { old := p.p; p.p = v; return old }
func (p *Pointer[T]) CompareAndSwap(old, new *T) bool {
	if p.p != old {
		return false
	}
	p.p = new
	return true
}

type Int64 struct{ v int64 }

func (p *Int64) Load() int64                        { return LoadInt64(&p.v) }
func (p *Int64) Store(v int64)                      { StoreInt64(&p.v, v) }
func (p *Int64) Swap(v int64) int64                 { return SwapInt64(&p.v, v) }
func (p *Int64) CompareAndSwap(old, new int64) bool { return CompareAndSwapInt64(&p.v, old, new) }
func (p *Int64) Add(delta int64) int64              { return AddInt64(&p.v, delta) }
func (p *Int64) And(mask int64) int64               { return AndInt64(&p.v, mask) }
func (p *Int64) Or(mask int64) int64                { return OrInt64(&p.v, mask) }

func LoadInt64(p *int64) int64          { return *p }
func StoreInt64(p *int64, v int64)      { *p = v }
func SwapInt64(p *int64, v int64) int64 { old := *p; *p = v; return old }
func CompareAndSwapInt64(p *int64, old, new int64) bool {
	if *p != old {
		return false
	}
	*p = new
	return true
}
func AddInt64(p *int64, delta int64) int64 { *p += delta; return *p }
func AndInt64(p *int64, mask int64) int64  { old := *p; *p &= mask; return old }
func OrInt64(p *int64, mask int64) int64   { old := *p; *p |= mask; return old }

type Bool struct{ v bool }

func (p *Bool) Load() bool       { return p.v }
func (p *Bool) Store(v bool)     { p.v = v }
func (p *Bool) Swap(v bool) bool { old := p.v; p.v = v; return old }
func (p *Bool) CompareAndSwap(old, new bool) bool {
	if p.v != old {
		return false
	}
	p.v = new
	return true
}
