package bytecode

import (
	"encoding/binary"
	"go/token"
	"slices"
	"unsafe"
)

type Reader struct {
	budget
	data                []byte
	pos                 int
	signatures          []*DebugSignature
	lastText, priorText string
}

func newReader(data []byte) *Reader {
	return &Reader{data: data, budget: budget{nodesLeft: maxNodes, bytesLeft: decodeLimit(HeaderSize + len(data))}}
}

// Keep the input slice fixed so scalar reads advance only an integer.
// Decoded values must be independent of the input buffer.
func (c *Reader) remaining() []byte { return c.data[c.pos:] }

// take consumes a span whose length was checked against the remaining input.
func (c *Reader) take(n int) []byte {
	data := c.remaining()[:n]
	c.pos += n
	return data
}

func (c *Reader) advanceVarint(size int) {
	if size <= 0 {
		panic(errData)
	}
	c.pos += size
}

func (c *Reader) number() uint64 {
	value, size := binary.Uvarint(c.remaining())
	c.advanceVarint(size)
	return value
}

func (c *Reader) Record(allowed uint64) uint64 {
	c.Begin()
	mask := c.number()
	if mask&^allowed != 0 {
		panic(errData)
	}
	return mask
}

func (c *Reader) signedNumber() int64 {
	value, size := binary.Varint(c.remaining())
	c.advanceVarint(size)
	return value
}

func ReadSigned[T signed](c *Reader, x *T) {
	c.visit()
	n := c.signedNumber()
	if int64(T(n)) != n {
		panic(errData)
	}
	*x = T(n)
}

func ReadUnsigned[T unsigned](c *Reader, x *T) {
	c.visit()
	n := c.number()
	if uint64(T(n)) != n {
		panic(errData)
	}
	*x = T(n)
}

// An ordinal either refers back to a complete declaration or introduces
// the next one. A forward reference never controls allocation.
func (c *Reader) signature(x **DebugSignature) {
	c.visit()
	id := c.number()
	n := uint64(len(c.signatures))
	if id > n {
		panic(errData)
	}
	if id < n {
		*x = c.signatures[id]
		return
	}
	c.reserve(1, unsafe.Sizeof(*x))
	ReadTarget(c, x)
	DecodeDebugSignature(c, *x)
	c.End()
	c.signatures = append(c.signatures, *x)
}

func (c *Reader) flag() bool {
	n := c.number()
	if n > 1 {
		panic(errData)
	}
	return n == 1
}

func ReadBool(c *Reader, x *bool) { c.visit(); *x = c.flag() }

func ReadText[T ~string](c *Reader, x *T) {
	c.visit()
	n := c.number()
	if n > uint64(len(c.remaining())) {
		panic(errData)
	}
	c.reserve(int(n), 1)
	// Call records often alternate names and signatures. Remember only
	// two owned strings and charge the full size on every occurrence.
	data := c.take(int(n))
	switch string(data) {
	case c.lastText:
	case c.priorText:
		c.lastText, c.priorText = c.priorText, c.lastText
	default:
		c.lastText, c.priorText = string(data), c.lastText
	}
	*x = T(c.lastText)
}

func ReadPointer[T any](c *Reader, x **T) bool {
	if !c.flag() {
		c.Begin()
		return false
	}
	ReadTarget(c, x)
	return true
}

func ReadTarget[T any](c *Reader, x **T) {
	c.Begin()
	c.reserve(1, unsafe.Sizeof(**x))
	*x = new(T)
}

// Zero encodes nil, other lengths are biased by one. Each element
// occupies at least one byte, even for an empty record.
func (c *Reader) count(limit int, width uintptr) int {
	n := c.number()
	if n == 0 {
		return -1
	}
	n--
	if n > uint64(limit) {
		panic(errLimit)
	}
	if n > uint64(len(c.remaining())) {
		panic(errData)
	}
	c.reserve(int(n), width)
	return int(n)
}

// listCount returns the number of elements to visit and whether to assign a slice.
func (c *Reader) listCount(limit int, width uintptr) (int, bool) {
	n := c.count(c.beginList(limit), width)
	return max(n, 0), n >= 0
}

// ReadSlice allocates directly so ordinary element types do not instantiate ReadBlock.
func ReadSlice[S ~[]E, E any](c *Reader, x *S) int {
	n, present := c.listCount(maxNodes, unsafe.Sizeof((*x)[0]))
	if present {
		*x = make(S, n)
	}
	return n
}

// ReadIndexed accepts a cleared table from a previous load. Ordinary
// slices may outlive the image, so they always get fresh storage.
func ReadIndexed[E any](c *Reader, x *Table[E]) int {
	n, present := c.listCount(maxEntries, unsafe.Sizeof((*x)[0]))
	if n > 0 && cap(*x) >= n {
		*x = (*x)[:n]
	} else if present {
		*x = make(Table[E], n)
	}
	return n
}

// Block hands out independent windows for a run of small slices. Each
// decoder owns its blocks. No window can append into the next field.
type Block[T any] []T

func (b *Block[T]) take(n, remaining int) []T {
	const maxBytes = 512
	if b == nil || n == 0 {
		return make([]T, n)
	}
	if n > len(*b) {
		// Keep a short tail for a later slice instead of discarding it.
		// At most one partial block per field can outlive the decode.
		width := int(unsafe.Sizeof((*b)[0]))
		if len(*b) != 0 || width == 0 {
			return make([]T, n)
		}
		count := min(remaining, maxBytes/width/n)
		if count < 2 {
			return make([]T, n)
		}
		*b = make([]T, n*count)
	}
	out := (*b)[:n:n]
	*b = (*b)[n:]
	return out
}

// ReadBlock checks the logical size before assigning storage. A nil block
// requests the ordinary per-slice allocation.
func ReadBlock[S ~[]T, T any](c *Reader, x *S, b *Block[T], remaining int) int {
	n, present := c.listCount(maxNodes, unsafe.Sizeof((*x)[0]))
	if present {
		*x = b.take(n, remaining)
	}
	return n
}

func readPacked[E any](c *Reader, minBytes int, block *Block[E], remaining int) []E {
	var elem E
	n := c.count(c.beginPacked(), unsafe.Sizeof(elem))
	if n < 0 {
		return nil
	}
	if n > len(c.remaining())/minBytes {
		panic(errData)
	}
	c.nodesLeft -= n
	return block.take(n, remaining)
}

func ReadInstructions[Op ~uint16, I ~instruction[Op]](c *Reader, x *[]I, block *Block[I], remaining int) {
	code := readPacked(c, 8, block, remaining)
	for j := range code {
		w := binary.LittleEndian.Uint64(c.take(8))
		code[j] = I{Op(w), uint16(w >> 16), uint16(w >> 32), uint16(w >> 48)}
	}
	*x = code
}

func (c *Reader) Positions(x *[]token.Pos, block *Block[token.Pos], remaining int) {
	positions := readPacked(c, 1, block, remaining)
	var last token.Pos
	for j := range positions {
		delta := c.signedNumber()
		if delta < -int64(last) || delta > int64(^uint(0)>>1)-int64(last) {
			panic(errData)
		}
		last += token.Pos(delta)
		positions[j] = last
	}
	*x = positions
}

func (c *Reader) Blob(x *[]byte) {
	c.visit()
	n := c.count(maxImageBytes, 1)
	if n < 0 {
		return
	}
	*x = slices.Clone(c.take(n))
}
