package bytecode

import (
	"encoding/binary"
	"go/token"
	"slices"
	"unsafe"
)

// Table is indexed by a 16-bit instruction operand.
type Table[T any] []T

const (
	maxEntries      = 1 << 16
	maxDepth        = 512
	maxNodes        = 8 << 20
	maxImageBytes   = 64 << 20
	maxDecodedBytes = 256 << 20
)

// A small image should not be able to spend the full allocation budget.
func decodeLimit(imageSize int) uintptr {
	const slack, expansion = 1 << 20, 64
	return uintptr(min(slack+expansion*uint64(imageSize), maxDecodedBytes))
}

type failure string

const (
	errData  failure = "ixgo2: invalid or truncated bytecode data"
	errLimit failure = "ixgo2: bytecode exceeds image limits"
)

func (e failure) Error() string { return string(e) }

// Stop traversal at the first malformed field, before allocating or
// descending further. Propagate unrelated panics unchanged.
func catch(err *error) {
	if x := recover(); x != nil {
		if why, ok := x.(failure); ok {
			*err = why
			return
		}
		panic(x)
	}
}

// Stream visits the source index and program under the same limits.
// Only the generated traversal knows the order and types of record fields.
type Stream struct {
	data             []byte
	writing          bool
	depth, nodesLeft int
	bytesLeft        uintptr
}

func (c *Stream) Writing() bool { return c.writing }

func newWriter() *Stream {
	return &Stream{writing: true, nodesLeft: maxNodes, bytesLeft: maxDecodedBytes}
}

func newReader(data []byte) *Stream {
	return &Stream{data: data, bytesLeft: decodeLimit(HeaderSize + len(data)), nodesLeft: maxNodes}
}

func (c *Stream) visit() {
	if c.nodesLeft == 0 || c.Writing() && len(c.data) > maxImageBytes {
		panic(errLimit)
	}
	c.nodesLeft--
}

// Check the product before creating a pointer target or slice. Sizeof
// is a compile-time constant for each instantiation, including private fields.
func (c *Stream) reserve(n int, size uintptr) {
	if n != 0 && size > c.bytesLeft/uintptr(n) {
		panic(errLimit)
	}
	c.bytesLeft -= uintptr(n) * size
}

func (c *Stream) number(n uint64) uint64 {
	if c.Writing() {
		c.data = binary.AppendUvarint(c.data, n)
		return n
	}
	value, size := binary.Uvarint(c.data)
	if size <= 0 {
		panic(errData)
	}
	c.data = c.data[size:]
	return value
}

func (c *Stream) Begin() {
	if c.depth >= maxDepth {
		panic(errLimit)
	}
	c.visit()
	c.depth++
}
func (c *Stream) End() { c.depth-- }

// Presence uses the declaration index as the bit position, so omitted
// private fields never shift the fields that follow.
func Presence(fields ...bool) uint64 {
	var mask uint64
	for i, ok := range fields {
		if ok {
			mask |= 1 << i
		}
	}
	return mask
}

func (c *Stream) Record(allowed, mask uint64) uint64 {
	c.Begin()
	mask = c.number(mask)
	if mask&^allowed != 0 {
		panic(errData)
	}
	return mask
}

func Signed[T ~int | ~int8 | ~int16 | ~int32 | ~int64](c *Stream, x *T) {
	c.visit()
	if c.Writing() {
		c.data = binary.AppendVarint(c.data, int64(*x))
		return
	}
	n, size := binary.Varint(c.data)
	if size <= 0 || int64(T(n)) != n {
		panic(errData)
	}
	c.data = c.data[size:]
	*x = T(n)
}

func Unsigned[T ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr](c *Stream, x *T) {
	c.visit()
	if c.Writing() {
		c.number(uint64(*x))
		return
	}
	n := c.number(0)
	if uint64(T(n)) != n {
		panic(errData)
	}
	*x = T(n)
}

// Booleans and pointer presence both use a single 0 or 1.
func (c *Stream) flag(value bool) bool {
	var n uint64
	if value {
		n = 1
	}
	n = c.number(n)
	if n > 1 {
		panic(errData)
	}
	return n == 1
}

func Bool(c *Stream, x *bool) {
	c.visit()
	value := c.flag(*x)
	if !c.Writing() {
		*x = value
	}
}

func Text[T ~string](c *Stream, x *T) {
	c.visit()
	n := c.number(uint64(len(*x)))
	if c.Writing() {
		if len(*x) > maxImageBytes-len(c.data) {
			panic(errLimit)
		}
		c.reserve(len(*x), 1)
		c.data = append(c.data, (*x)...)
		return
	}
	if n > uint64(len(c.data)) {
		panic(errData)
	}
	c.reserve(int(n), 1)
	*x = T(c.data[:n])
	c.data = c.data[n:]
}

func Pointer[T any](c *Stream, x **T) bool {
	c.Begin()
	if !c.flag(*x != nil) {
		return false
	}
	c.reserve(1, unsafe.Sizeof(**x))
	if !c.Writing() {
		*x = new(T)
	}
	return true
}

// Zero means nil. All other lengths are biased by one. Even an empty
// record has a one-byte mask, so bound the count before converting to int.
func (c *Stream) count(length int, isNil bool, limit int, width uintptr) int {
	n := uint64(length) + 1
	if isNil {
		n = 0
	}
	n = c.number(n)
	if n == 0 {
		return -1
	}
	n--
	if n > uint64(limit) {
		panic(errLimit)
	}
	if c.Writing() {
		if int(n) > maxImageBytes-len(c.data) {
			panic(errLimit)
		}
	} else if n > uint64(len(c.data)) {
		panic(errData)
	}
	c.reserve(int(n), width)
	return int(n)
}

func Slice[S ~[]E, E any](c *Stream, x *S) int  { return list(c, x, c.nodesLeft) }
func Indexed[E any](c *Stream, x *Table[E]) int { return list(c, x, maxEntries) }

func list[S ~[]E, E any](c *Stream, x *S, limit int) int {
	c.Begin()
	n := c.count(len(*x), *x == nil, min(limit, c.nodesLeft), unsafe.Sizeof((*x)[0]))
	if n < 0 {
		return 0
	}
	if !c.Writing() {
		*x = make(S, n)
	}
	return n
}

// Packed elements bypass the normal element visit. Charge them in bulk.
func (c *Stream) packed(length int, isNil bool, width uintptr) int {
	c.visit()
	n := c.count(length, isNil, min(maxEntries, c.nodesLeft), width)
	if n >= 0 {
		c.nodesLeft -= n
	}
	return n
}

func (c *Stream) Instructions(x *[]Instruction) {
	n := c.packed(len(*x), *x == nil, 8)
	if n < 0 {
		return
	}
	if c.Writing() {
		if 8*n > maxImageBytes-len(c.data) {
			panic(errLimit)
		}
		c.data = slices.Grow(c.data, 8*n)
		for _, in := range *x {
			word := uint64(in.Op) | uint64(in.D)<<16 | uint64(in.A)<<32 | uint64(in.B)<<48
			c.data = binary.LittleEndian.AppendUint64(c.data, word)
		}
		return
	}
	if n > len(c.data)/8 {
		panic(errData)
	}
	code := make([]Instruction, n)
	for j := range code {
		w := binary.LittleEndian.Uint64(c.data)
		c.data = c.data[8:]
		code[j] = Instruction{Op: WireOpcode(w), D: uint16(w >> 16), A: uint16(w >> 32), B: uint16(w >> 48)}
	}
	*x = code
}

func (c *Stream) Positions(x *[]token.Pos) {
	n := c.packed(len(*x), *x == nil, unsafe.Sizeof(token.Pos(0)))
	if n < 0 {
		return
	}
	var last token.Pos
	if c.Writing() {
		for _, pos := range *x {
			if pos < 0 {
				panic(errData)
			}
			c.data = binary.AppendVarint(c.data, int64(pos-last))
			last = pos
		}
		return
	}
	positions := make([]token.Pos, n)
	for j := range positions {
		delta, size := binary.Varint(c.data)
		if size <= 0 || delta < -int64(last) || delta > int64(^uint(0)>>1)-int64(last) {
			panic(errData)
		}
		c.data = c.data[size:]
		last += token.Pos(delta)
		positions[j] = last
	}
	*x = positions
}

func (c *Stream) Blob(x *[]byte) {
	c.visit()
	n := c.count(len(*x), *x == nil, maxImageBytes, 1)
	if n < 0 {
		return
	}
	if c.Writing() {
		c.data = append(c.data, (*x)...)
		return
	}
	*x = slices.Clone(c.data[:n])
	c.data = c.data[n:]
}
