package bytecode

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

// Each traversal shares its limits across the file index and the program.
type budget struct {
	depth, nodesLeft int
	bytesLeft        uintptr
}

func (c *budget) visit() {
	if c.nodesLeft == 0 {
		panic(errLimit)
	}
	c.nodesLeft--
}

// Check the product before creating a pointer target or slice. Sizeof
// is a compile-time constant for each instantiation, including private fields.
func (c *budget) reserve(n int, size uintptr) {
	if n != 0 && size > c.bytesLeft/uintptr(n) {
		panic(errLimit)
	}
	c.bytesLeft -= uintptr(n) * size
}

func (c *budget) Begin() {
	if c.depth >= maxDepth {
		panic(errLimit)
	}
	c.visit()
	c.depth++
}
func (c *budget) End() { c.depth-- }

// Count the container before bounding its elements by the remaining nodes.
func (c *budget) beginList(limit int) int {
	c.Begin()
	return min(limit, c.nodesLeft)
}

// Packed blocks have no nested traversal or individual element visits.
func (c *budget) beginPacked() int {
	c.visit()
	return min(maxEntries, c.nodesLeft)
}

type signed interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64
}
type unsigned interface {
	~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}
