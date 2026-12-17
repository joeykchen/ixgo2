package base

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func copied() (caught bool) {
	defer func() { caught = recover() != nil }()
	var a strings.Builder
	a.WriteString("x")
	b := a
	b.WriteByte('y')
	return false
}

func Run() string {
	if !errorTree() {
		return "errors"
	}
	if !formatted() {
		return "format"
	}
	if !streams() {
		return "streams"
	}
	d, err := time.ParseDuration("-1.25s")
	if err != nil || d.Milliseconds() != -1250 || d.Seconds() != -1.25 || d.String() != "-1.25s" {
		return "duration"
	}
	if _, err := time.ParseDuration("1"); err == nil {
		return "duration error"
	}
	var ok atomic.Bool
	if !ok.CompareAndSwap(false, true) || !ok.Swap(false) || ok.Load() {
		return "atomic"
	}
	p := &sync.Pool{New: func() any { return 42 }}
	if p.Get().(int) != 42 {
		return "pool"
	}
	p.Put(nil)
	p.Put(7)
	if v := p.Get().(int); v != 7 && v != 42 {
		return "pool get"
	}
	if bytes.Compare(nil, []byte{}) != 0 || bytes.Compare([]byte{1}, []byte{1, 0}) >= 0 || bytes.Compare([]byte{2}, []byte{1, 4}) <= 0 || !bytes.Equal(nil, []byte{}) {
		return "bytes"
	}
	if strings.IndexByte("你好", 0xbd) != 1 || strings.IndexByte("abc", 'z') != -1 {
		return "index"
	}
	var b strings.Builder
	b.Grow(16)
	if b.Cap() < 16 {
		return "grow"
	}
	b.WriteString("abc")
	b.WriteByte('d')
	n, err := b.WriteRune('界')
	if n != 3 || err != nil || b.Len() != 7 || !copied() {
		return "builder"
	}
	s := b.String()
	b.Reset()
	b.Write([]byte("xy"))
	return s + " " + b.String()
}

type short struct{}

func (short) Write(p []byte) (int, error) { return 1, nil }

func streams() bool {
	var b bytes.Buffer
	n, err := io.Copy(&b, strings.NewReader("abc"))
	if err != nil || n != 3 || b.String() != "abc" {
		return false
	}
	n, err = io.CopyBuffer(short{}, strings.NewReader("xyz"), make([]byte, 2))
	if n != 1 || err != io.ErrShortWrite {
		return false
	}
	n, err = io.Copy(&b, bytes.NewReader([]byte("def")))
	if n != 3 || err != nil || b.String() != "abcdef" {
		return false
	}
	s := []byte("a::b::::c")
	parts := bytes.Split(s, []byte("::"))
	parts[1][0] = 'B'
	if len(parts) != 4 || cap(parts[0]) != 1 || string(s) != "a::B::::c" || bytes.SplitN(s, nil, 0) != nil || bytes.Split(nil, nil) == nil {
		return false
	}
	runes := bytes.SplitN([]byte("界ab"), nil, 2)
	return len(runes) == 2 && string(runes[0]) == "界" && string(runes[1]) == "ab"
}

func formatted() bool {
	var out bytes.Buffer
	n, err := fmt.Fprintf(&out, "%02d %s", 4, "go")
	if err != nil || n != 5 || out.String() != "04 go" {
		return false
	}
	var i int
	var s string
	n, err = fmt.Sscanf(out.String(), "%d %s", &i, &s)
	if err != nil || n != 2 || i != 4 || s != "go" {
		return false
	}
	n, err = fmt.Sscan("17 42", &i, &i)
	if err != nil || n != 2 || i != 42 {
		return false
	}
	n, err = fmt.Sscanln("7 bad", &i, &i)
	if err == nil || n != 1 || i != 7 {
		return false
	}
	out.Reset()
	fmt.Fprint(&out, "a", 2)
	fmt.Fprintln(&out, "b", 3)
	return out.String() == "a2b 3\n"
}

type failure string

func (f failure) Error() string     { return string(f) }
func (f failure) Is(err error) bool { return err.Error() == "custom" }

func errorTree() bool {
	a, b := errors.New("a"), errors.New("b")
	wrapped := fmt.Errorf("bad: %w", a)
	tree := errors.Join(nil, wrapped, failure("f"))
	if errors.Join(nil, nil) != nil || tree.Error() != "bad: a\nf" || !errors.Is(tree, a) || errors.Is(tree, b) || !errors.Is(tree, errors.New("custom")) {
		return false
	}
	if errors.Unwrap(tree) != nil || errors.Unwrap(wrapped) != a || !errors.Is(fmt.Errorf("%w: %w", a, b), b) {
		return false
	}
	var dst failure
	if !errors.As(tree, &dst) || dst != "f" {
		return false
	}
	var anyErr error
	if !errors.As(tree, &anyErr) || anyErr != tree {
		return false
	}
	return !errors.As(b, &dst)
}
