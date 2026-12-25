package engine

import (
	"io"
	"io/fs"
)

// The three numbers in the script's os.File refer only to this instance.
// No script value holds a host file, reader or writer.
func (i *Instance) streamError(fd int) error {
	if fd < 0 || fd >= len(i.closedStreams) {
		return fs.ErrInvalid
	}
	if i.closedStreams[fd] {
		return fs.ErrClosed
	}
	return nil
}

func (i *Instance) readStream(fd int, p []byte) (int, error) {
	if err := i.streamError(fd); err != nil {
		return 0, err
	}
	if fd != 0 {
		return 0, fs.ErrInvalid
	}
	if i.config.Stdin == nil {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	return i.config.Stdin.Read(p)
}

func (i *Instance) writeStream(fd int, p []byte) (int, error) {
	if err := i.streamError(fd); err != nil {
		return 0, err
	}
	var w io.Writer
	switch fd {
	case 1:
		w = i.config.Stdout
	case 2:
		w = i.config.Stderr
	default:
		return 0, fs.ErrInvalid
	}
	if w == nil {
		return len(p), nil
	}
	n, err := w.Write(p)
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

func (q *querySet) bindStreams() {
	q.function("os.readStream", (func(int, []byte) (int, error))(nil), func(i *Instance, r []Slot) {
		n, err := i.readStream(r[0].I, sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	})
	q.function("os.writeStream", (func(int, []byte) (int, error))(nil), func(i *Instance, r []Slot) {
		n, err := i.writeStream(r[0].I, sliceOf[byte](r[1].X))
		r[0], r[1] = Slot{I: n}, Slot{X: err}
	})
	q.function("os.closeStream", (func(int) error)(nil), func(i *Instance, r []Slot) {
		fd := r[0].I
		err := i.streamError(fd)
		if err == nil {
			i.closedStreams[fd] = true
		}
		r[0] = Slot{X: err}
	})
}
