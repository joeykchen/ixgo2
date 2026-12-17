// Package bytes implements the in-memory buffer operations available to scripts.
package bytes

import (
	"errors"
	"io"
	"strings"
)

type Buffer struct {
	data []byte
	off  int
}

func NewBuffer(data []byte) *Buffer    { return &Buffer{data: data} }
func NewBufferString(s string) *Buffer { return NewBuffer([]byte(s)) }
func (b *Buffer) Len() int             { return len(b.data) - b.off }
func (b *Buffer) Cap() int             { return cap(b.data) }
func (b *Buffer) Bytes() []byte        { return b.data[b.off:] }
func (b *Buffer) Reset()               { b.data = b.data[:0]; b.off = 0 }
func (b *Buffer) String() string {
	if b == nil {
		return "<nil>"
	}
	return string(b.Bytes())
}

func (b *Buffer) writable() []byte {
	if b.Len() == 0 {
		b.Reset()
	}
	return b.data
}

func (b *Buffer) Write(p []byte) (int, error) {
	b.data = append(b.writable(), p...)
	return len(p), nil
}

func (b *Buffer) WriteString(s string) (int, error) {
	b.data = append(b.writable(), s...)
	return len(s), nil
}

func (b *Buffer) WriteByte(v byte) error {
	b.data = append(b.writable(), v)
	return nil
}

func (b *Buffer) Read(p []byte) (int, error) {
	if b.Len() == 0 {
		b.Reset()
		if len(p) != 0 {
			return 0, io.EOF
		}
		return 0, nil
	}
	n := copy(p, b.Bytes())
	b.off += n
	return n, nil
}

func (b *Buffer) ReadByte() (byte, error) {
	if b.Len() == 0 {
		b.Reset()
		return 0, io.EOF
	}
	v := b.data[b.off]
	b.off++
	return v, nil
}

// Reader follows the caller's slice without copying it. Reads advance off,
// while ReadAt and Size are independent of the cursor.
type Reader struct {
	data      []byte
	off       int64
	runeWidth int
}

func NewReader(data []byte) *Reader { return &Reader{data: data} }
func (r *Reader) Reset(data []byte) { *r = Reader{data: data} }
func (r *Reader) Len() int          { return int(max(r.Size()-r.off, 0)) }
func (r *Reader) Size() int64       { return int64(len(r.data)) }

func (r *Reader) Read(p []byte) (int, error) {
	if r.Len() == 0 {
		return 0, io.EOF
	}
	r.runeWidth = 0
	n := copy(p, r.data[r.off:])
	r.off += int64(n)
	return n, nil
}

func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("bytes.Reader.ReadAt: negative offset")
	}
	if off >= r.Size() {
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *Reader) ReadByte() (byte, error) {
	r.runeWidth = 0
	if r.Len() == 0 {
		return 0, io.EOF
	}
	v := r.data[r.off]
	r.off++
	return v, nil
}

func (r *Reader) UnreadByte() error {
	if r.off == 0 {
		return errors.New("bytes.Reader.UnreadByte: at beginning of slice")
	}
	r.runeWidth = 0
	r.off--
	return nil
}

func (r *Reader) ReadRune() (rune, int, error) {
	r.runeWidth = 0
	if r.Len() == 0 {
		return 0, 0, io.EOF
	}
	// Keep the conversion bounded by the maximum UTF-8 width. The
	// second range index gives the width even for malformed input.
	b := r.data[r.off:][:min(4, r.Len())]
	width := len(b)
	var ch rune
	for i, v := range string(b) {
		if i > 0 {
			width = i
			break
		}
		ch = v
	}
	r.runeWidth = width
	r.off += int64(width)
	return ch, width, nil
}

func (r *Reader) UnreadRune() error {
	if r.off == 0 {
		return errors.New("bytes.Reader.UnreadRune: at beginning of slice")
	}
	if r.runeWidth == 0 {
		return errors.New("bytes.Reader.UnreadRune: previous operation was not ReadRune")
	}
	r.off -= int64(r.runeWidth)
	r.runeWidth = 0
	return nil
}

func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	r.runeWidth = 0
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.off
	case io.SeekEnd:
		offset += r.Size()
	default:
		return 0, errors.New("bytes.Reader.Seek: invalid whence")
	}
	if offset < 0 {
		return 0, errors.New("bytes.Reader.Seek: negative position")
	}
	r.off = offset
	return r.off, nil
}

func (r *Reader) WriteTo(w io.Writer) (int64, error) {
	r.runeWidth = 0
	size := r.Len()
	if size == 0 {
		return 0, nil
	}
	n, err := w.Write(r.data[r.off:])
	if n > size {
		panic("bytes.Reader.WriteTo: invalid Write count")
	}
	r.off += int64(n)
	if n < size && err == nil {
		err = io.ErrShortWrite
	}
	return int64(n), err
}

func Equal(a, b []byte) bool { return len(a) == len(b) && Compare(a, b) == 0 }

func Compare(a, b []byte) int {
	for i, n := 0, min(len(a), len(b)); i < n; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func Split(s, sep []byte) [][]byte { return SplitN(s, sep, -1) }

func SplitN(s, sep []byte, n int) [][]byte {
	if n == 0 {
		return nil
	}
	parts := make([][]byte, 0)
	start := 0
	if len(sep) == 0 {
		if len(s) == 0 {
			return parts
		}
		// Empty separators split at UTF-8 boundaries, including malformed bytes.
		for i := range string(s) {
			if n == 1 {
				break
			}
			if i != 0 {
				parts = append(parts, s[start:i:i])
				start = i
				n--
			}
		}
	} else {
		rest, delimiter := string(s), string(sep)
		for n != 1 {
			head, tail, ok := strings.Cut(rest, delimiter)
			if !ok {
				break
			}
			end := start + len(head)
			parts = append(parts, s[start:end:end])
			start, rest = end+len(sep), tail
			n--
		}
	}
	return append(parts, s[start:])
}
