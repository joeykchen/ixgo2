// Package atomic implements short, indivisible operations for the
// cooperative script scheduler. These values never cross into host threads.
package atomic

var sameType func(any, any) bool

// Value holds a single concrete type after its first successful write.
type Value struct{ v any }

func (v *Value) Load() any { return v.v }

func (v *Value) check(op string, old, next any) {
	if next == nil {
		panic("sync/atomic: " + op + " of nil value into Value")
	}
	if old != nil && !sameType(old, next) {
		panic("sync/atomic: compare and swap of inconsistently typed values")
	}
	if v.v != nil && !sameType(v.v, next) {
		panic("sync/atomic: " + op + " of inconsistently typed value into Value")
	}
}

func (v *Value) Store(val any) {
	v.check("store", nil, val)
	v.v = val
}

func (v *Value) Swap(new any) any {
	v.check("swap", nil, new)
	return swap(&v.v, new)
}

func (v *Value) CompareAndSwap(old, new any) bool {
	v.check("compare and swap", old, new)
	return compareAndSwap(&v.v, old, new)
}

func swap[T any](p *T, v T) T {
	old := *p
	*p = v
	return old
}

func compareAndSwap[T comparable](p *T, old, new T) bool {
	if *p != old {
		return false
	}
	*p = new
	return true
}

type integer interface {
	int32 | int64 | uint32 | uint64 | uintptr
}

func and[T integer](p *T, mask T) T {
	old := *p
	*p = old & mask
	return old
}

func or[T integer](p *T, mask T) T {
	old := *p
	*p = old | mask
	return old
}

type Pointer[T any] struct{ p *T }

func (p *Pointer[T]) Load() *T                        { return p.p }
func (p *Pointer[T]) Store(v *T)                      { p.p = v }
func (p *Pointer[T]) Swap(v *T) *T                    { return swap(&p.p, v) }
func (p *Pointer[T]) CompareAndSwap(old, new *T) bool { return compareAndSwap(&p.p, old, new) }

type Bool struct{ v uint32 }

func (p *Bool) Load() bool       { return LoadUint32(&p.v) != 0 }
func (p *Bool) Store(v bool)     { StoreUint32(&p.v, bool32(v)) }
func (p *Bool) Swap(v bool) bool { return SwapUint32(&p.v, bool32(v)) != 0 }
func (p *Bool) CompareAndSwap(old, new bool) bool {
	return CompareAndSwapUint32(&p.v, bool32(old), bool32(new))
}

func bool32(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

// Integer methods call the concrete package functions so a host override
// also applies when a script uses the typed API.
type Int32 struct{ v int32 }

func (p *Int32) Load() int32                        { return LoadInt32(&p.v) }
func (p *Int32) Store(v int32)                      { StoreInt32(&p.v, v) }
func (p *Int32) Swap(v int32) int32                 { return SwapInt32(&p.v, v) }
func (p *Int32) CompareAndSwap(old, new int32) bool { return CompareAndSwapInt32(&p.v, old, new) }
func (p *Int32) Add(delta int32) int32              { return AddInt32(&p.v, delta) }
func (p *Int32) And(mask int32) int32               { return AndInt32(&p.v, mask) }
func (p *Int32) Or(mask int32) int32                { return OrInt32(&p.v, mask) }

func LoadInt32(p *int32) int32                          { return *p }
func StoreInt32(p *int32, v int32)                      { *p = v }
func SwapInt32(p *int32, v int32) int32                 { return swap(p, v) }
func CompareAndSwapInt32(p *int32, old, new int32) bool { return compareAndSwap(p, old, new) }
func AddInt32(p *int32, delta int32) int32              { v := *p + delta; *p = v; return v }
func AndInt32(p *int32, mask int32) int32               { return and(p, mask) }
func OrInt32(p *int32, mask int32) int32                { return or(p, mask) }

type Int64 struct{ v int64 }

func (p *Int64) Load() int64                        { return LoadInt64(&p.v) }
func (p *Int64) Store(v int64)                      { StoreInt64(&p.v, v) }
func (p *Int64) Swap(v int64) int64                 { return SwapInt64(&p.v, v) }
func (p *Int64) CompareAndSwap(old, new int64) bool { return CompareAndSwapInt64(&p.v, old, new) }
func (p *Int64) Add(delta int64) int64              { return AddInt64(&p.v, delta) }
func (p *Int64) And(mask int64) int64               { return AndInt64(&p.v, mask) }
func (p *Int64) Or(mask int64) int64                { return OrInt64(&p.v, mask) }

func LoadInt64(p *int64) int64                          { return *p }
func StoreInt64(p *int64, v int64)                      { *p = v }
func SwapInt64(p *int64, v int64) int64                 { return swap(p, v) }
func CompareAndSwapInt64(p *int64, old, new int64) bool { return compareAndSwap(p, old, new) }
func AddInt64(p *int64, delta int64) int64              { v := *p + delta; *p = v; return v }
func AndInt64(p *int64, mask int64) int64               { return and(p, mask) }
func OrInt64(p *int64, mask int64) int64                { return or(p, mask) }

type Uint32 struct{ v uint32 }

func (p *Uint32) Load() uint32                        { return LoadUint32(&p.v) }
func (p *Uint32) Store(v uint32)                      { StoreUint32(&p.v, v) }
func (p *Uint32) Swap(v uint32) uint32                { return SwapUint32(&p.v, v) }
func (p *Uint32) CompareAndSwap(old, new uint32) bool { return CompareAndSwapUint32(&p.v, old, new) }
func (p *Uint32) Add(delta uint32) uint32             { return AddUint32(&p.v, delta) }
func (p *Uint32) And(mask uint32) uint32              { return AndUint32(&p.v, mask) }
func (p *Uint32) Or(mask uint32) uint32               { return OrUint32(&p.v, mask) }

func LoadUint32(p *uint32) uint32                          { return *p }
func StoreUint32(p *uint32, v uint32)                      { *p = v }
func SwapUint32(p *uint32, v uint32) uint32                { return swap(p, v) }
func CompareAndSwapUint32(p *uint32, old, new uint32) bool { return compareAndSwap(p, old, new) }
func AddUint32(p *uint32, delta uint32) uint32             { v := *p + delta; *p = v; return v }
func AndUint32(p *uint32, mask uint32) uint32              { return and(p, mask) }
func OrUint32(p *uint32, mask uint32) uint32               { return or(p, mask) }

type Uint64 struct{ v uint64 }

func (p *Uint64) Load() uint64                        { return LoadUint64(&p.v) }
func (p *Uint64) Store(v uint64)                      { StoreUint64(&p.v, v) }
func (p *Uint64) Swap(v uint64) uint64                { return SwapUint64(&p.v, v) }
func (p *Uint64) CompareAndSwap(old, new uint64) bool { return CompareAndSwapUint64(&p.v, old, new) }
func (p *Uint64) Add(delta uint64) uint64             { return AddUint64(&p.v, delta) }
func (p *Uint64) And(mask uint64) uint64              { return AndUint64(&p.v, mask) }
func (p *Uint64) Or(mask uint64) uint64               { return OrUint64(&p.v, mask) }

func LoadUint64(p *uint64) uint64                          { return *p }
func StoreUint64(p *uint64, v uint64)                      { *p = v }
func SwapUint64(p *uint64, v uint64) uint64                { return swap(p, v) }
func CompareAndSwapUint64(p *uint64, old, new uint64) bool { return compareAndSwap(p, old, new) }
func AddUint64(p *uint64, delta uint64) uint64             { v := *p + delta; *p = v; return v }
func AndUint64(p *uint64, mask uint64) uint64              { return and(p, mask) }
func OrUint64(p *uint64, mask uint64) uint64               { return or(p, mask) }

type Uintptr struct{ v uintptr }

func (p *Uintptr) Load() uintptr                        { return LoadUintptr(&p.v) }
func (p *Uintptr) Store(v uintptr)                      { StoreUintptr(&p.v, v) }
func (p *Uintptr) Swap(v uintptr) uintptr               { return SwapUintptr(&p.v, v) }
func (p *Uintptr) CompareAndSwap(old, new uintptr) bool { return CompareAndSwapUintptr(&p.v, old, new) }
func (p *Uintptr) Add(delta uintptr) uintptr            { return AddUintptr(&p.v, delta) }
func (p *Uintptr) And(mask uintptr) uintptr             { return AndUintptr(&p.v, mask) }
func (p *Uintptr) Or(mask uintptr) uintptr              { return OrUintptr(&p.v, mask) }

func LoadUintptr(p *uintptr) uintptr                          { return *p }
func StoreUintptr(p *uintptr, v uintptr)                      { *p = v }
func SwapUintptr(p *uintptr, v uintptr) uintptr               { return swap(p, v) }
func CompareAndSwapUintptr(p *uintptr, old, new uintptr) bool { return compareAndSwap(p, old, new) }
func AddUintptr(p *uintptr, delta uintptr) uintptr            { v := *p + delta; *p = v; return v }
func AndUintptr(p *uintptr, mask uintptr) uintptr             { return and(p, mask) }
func OrUintptr(p *uintptr, mask uintptr) uintptr              { return or(p, mask) }
