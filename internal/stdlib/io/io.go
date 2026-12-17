// Package io extends the built-in Reader and EOF bindings.
package io

import "io"

// ReadAll runs each Read and retry on the caller's instruction budget.
// Append enforces the same size limit as other script slices.
func ReadAll(r io.Reader) ([]byte, error) {
	data := make([]byte, 0)
	buf := make([]byte, 512)
	for {
		n, err := r.Read(buf)
		data = append(data, buf[:n]...)
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return data, err
		}
	}
}

const (
	SeekStart = iota
	SeekCurrent
	SeekEnd
)

type WriterTo interface {
	WriteTo(io.Writer) (int64, error)
}
type ReaderFrom interface {
	ReadFrom(io.Reader) (int64, error)
}

func WriteString(w io.Writer, s string) (int, error) {
	if v, ok := w.(io.StringWriter); ok {
		return v.WriteString(s)
	}
	return w.Write([]byte(s))
}

type invalidWrite struct{}

func (invalidWrite) Error() string { return "invalid write result" }

func Copy(dst io.Writer, src io.Reader) (int64, error) {
	return CopyBuffer(dst, src, nil)
}

func CopyBuffer(dst io.Writer, src io.Reader, buf []byte) (int64, error) {
	if buf != nil && len(buf) == 0 {
		panic("empty buffer in CopyBuffer")
	}
	if w, ok := src.(WriterTo); ok {
		return w.WriteTo(dst)
	}
	if r, ok := dst.(ReaderFrom); ok {
		return r.ReadFrom(src)
	}
	if buf == nil {
		buf = make([]byte, 32768)
	}
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if written < 0 || written > n {
				written = 0
				if writeErr == nil {
					writeErr = invalidWrite{}
				}
			}
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}
