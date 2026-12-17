// Package maphash uses native seeded hash states and script map equality.
package maphash

type Seed struct{ v any }

type Hash struct {
	state any
	_     [0]func() // Hash is not comparable.
}

var makeSeed func() any
var start func(any) any
var seed func(any) any
var bytes func(any, []byte) uint64
var stringHash func(any, string) uint64
var writeByte func(any, byte) any
var write func(any, []byte) any
var writeString func(any, string) any
var sum64 func(any) uint64
var sum func(any, []byte) []byte
var hashValue func(any, any) uint64
var writeComparable func(any, any) any

func MakeSeed() Seed { return Seed{makeSeed()} }

func (h *Hash) current() any {
	if h.state == nil {
		h.SetSeed(MakeSeed())
	}
	return h.state
}

func (h *Hash) Seed() Seed          { return Seed{seed(h.current())} }
func (h *Hash) SetSeed(s Seed)      { h.state = start(s.v) }
func (h *Hash) Reset()              { h.SetSeed(h.Seed()) }
func (h *Hash) Sum64() uint64       { return sum64(h.current()) }
func (h *Hash) Sum(b []byte) []byte { return sum(h.current(), b) }
func (h *Hash) Size() int           { return 8 }
func (h *Hash) BlockSize() int      { return 128 }

func (h *Hash) Write(b []byte) (int, error) {
	h.state = write(h.current(), b)
	return len(b), nil
}

func (h *Hash) WriteString(s string) (int, error) {
	h.state = writeString(h.current(), s)
	return len(s), nil
}

func (h *Hash) WriteByte(b byte) error {
	h.state = writeByte(h.current(), b)
	return nil
}

func Bytes(s Seed, b []byte) uint64               { return bytes(s.v, b) }
func String(s Seed, v string) uint64              { return stringHash(s.v, v) }
func Comparable[T comparable](s Seed, v T) uint64 { return hashValue(s.v, any(v)) }
func WriteComparable[T comparable](h *Hash, v T)  { h.state = writeComparable(h.current(), any(v)) }

type Hasher[T any] interface {
	Hash(*Hash, T)
	Equal(T, T) bool
}

type ComparableHasher[T comparable] struct{ _ [0]func() }

func (ComparableHasher[T]) Equal(x, y T) bool { return x == y }
func (ComparableHasher[T]) Hash(h *Hash, v T) { WriteComparable(h, v) }
