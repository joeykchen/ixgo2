// Package strings provides script-owned readers and builders alongside native text operations.
package strings

import "io"

type Reader struct {
	s      string
	offset int
}

func NewReader(s string) *Reader { return &Reader{s: s} }
func (r *Reader) Len() int       { return len(r.s) - r.offset }
func (r *Reader) Size() int64    { return int64(len(r.s)) }
func (r *Reader) Reset(s string) { r.s = s; r.offset = 0 }
func (r *Reader) Read(dst []byte) (int, error) {
	if r.Len() == 0 {
		return 0, io.EOF
	}
	n := copy(dst, r.s[r.offset:])
	r.offset += n
	return n, nil
}
func (r *Reader) ReadByte() (byte, error) {
	if r.Len() == 0 {
		return 0, io.EOF
	}
	b := r.s[r.offset]
	r.offset++
	return b, nil
}

// A Builder must not be copied after its first use.
type Builder struct {
	owner *Builder
	data  []byte
}

func (b *Builder) check() {
	if b.owner == nil {
		b.owner = b
	} else if b.owner != b {
		panic("strings: illegal use of non-zero Builder copied by value")
	}
}
func (b *Builder) Len() int       { return len(b.data) }
func (b *Builder) Cap() int       { return cap(b.data) }
func (b *Builder) String() string { return string(b.data) }
func (b *Builder) Reset()         { *b = Builder{} }
func (b *Builder) Grow(n int) {
	b.check()
	if n < 0 {
		panic("strings.Builder.Grow: negative count")
	}
	if n > cap(b.data)-len(b.data) {
		buf := make([]byte, len(b.data), len(b.data)+n)
		copy(buf, b.data)
		b.data = buf
	}
}
func (b *Builder) Write(data []byte) (int, error) {
	b.check()
	b.data = append(b.data, data...)
	return len(data), nil
}
func (b *Builder) WriteString(s string) (int, error) {
	b.check()
	b.data = append(b.data, s...)
	return len(s), nil
}
func (b *Builder) WriteRune(r rune) (int, error) { return b.WriteString(string(r)) }
func (b *Builder) WriteByte(v byte) error {
	b.check()
	b.data = append(b.data, v)
	return nil
}

func IndexByte(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

// Keep the native replacement table private. Calls into a script writer
// must stay on the caller's instruction budget.
type Replacer struct{ table any }

var newReplacer func([]string) any
var replace func(any, string) string

func NewReplacer(oldnew ...string) *Replacer { return &Replacer{newReplacer(oldnew)} }

func (r *Replacer) Replace(s string) string {
	if r.table == nil {
		return s
	}
	return replace(r.table, s)
}

func (r *Replacer) WriteString(w io.Writer, s string) (int, error) {
	return io.WriteString(w, r.Replace(s))
}
