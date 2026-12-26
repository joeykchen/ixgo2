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

type instanceStdout struct{ instance *Instance }

func (w instanceStdout) Write(p []byte) (int, error) {
	if err := w.instance.streamError(1); err != nil {
		return 0, err
	}
	return w.instance.writeStream(1, p)
}

func (q *querySet) bindProcess() {
	q.function("os.initialState", (func() ([]string, map[string]string))(nil), func(i *Instance, r []Slot) {
		args, env := i.config.Args, i.config.Env
		if args == nil {
			args = []string{"main"}
		}
		if env == nil {
			env = make(map[string]string)
		}
		r[0], r[1] = Strings(args).slot, MapValue(env).slot
	})

	// Validate once at the query boundary. A closed endpoint stays closed
	// even through copied File values and reassigned standard variables.
	transfer := func(name string, op func(*Instance, int, []byte) (int, error)) {
		q.function(name, (func(int, []byte) (int, error))(nil), func(i *Instance, r []Slot) {
			fd := r[0].I
			n, err := 0, i.streamError(fd)
			if err == nil {
				n, err = op(i, fd, sliceOf[byte](r[1].X))
			}
			r[0], r[1] = Slot{I: n}, Slot{X: err}
		})
	}
	transfer("os.readStream", (*Instance).readStream)
	transfer("os.writeStream", (*Instance).writeStream)
	q.function("os.closeStream", (func(int) error)(nil), func(i *Instance, r []Slot) {
		fd := r[0].I
		err := i.streamError(fd)
		if err == nil {
			i.closedStreams[fd] = true
		}
		r[0] = Slot{X: err}
	})
}
