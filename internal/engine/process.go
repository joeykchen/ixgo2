package engine

import (
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/vm"
)

type processState struct {
	host      any
	locals    map[*hostBinding]adapter
	args      []string
	env       map[string]string
	lookupEnv func(string) (string, bool)
	getenv    func(string) string
	stdin     io.Reader
	output    [2]io.Writer // stdout and stderr
}

func validEnvironment(env map[string]string) bool {
	for key, value := range env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return false
		}
	}
	return true
}

// Only instances with host-supplied process state need this storage.
// Keep it in the same allocation as the instance.
func allocInstance(c *InstanceConfig) *Instance {
	if c.Host == nil && c.Stdout == nil && c.Stderr == nil && c.Stdin == nil && c.Args == nil && c.Env == nil && c.LookupEnv == nil && c.Getenv == nil {
		return new(Instance)
	}
	args, env := slices.Clone(c.Args), maps.Clone(c.Env)
	x := new(struct {
		Instance
		state processState
	})
	x.state.host = c.Host
	x.state.args = args
	x.state.env = env
	x.state.lookupEnv = c.LookupEnv
	x.state.getenv = c.Getenv
	x.state.stdin = c.Stdin
	x.state.output = [2]io.Writer{c.Stdout, c.Stderr}
	x.process = &x.state
	return &x.Instance
}

func (i *Instance) hostContext() any {
	if i.process == nil {
		return nil
	}
	return i.process.host
}

// The three numbers in the script's os.File refer only to this instance.
// No script value holds a host file, reader or writer.
func (i *Instance) streamError(fd int) error {
	if fd < 0 || fd > 2 {
		return fs.ErrInvalid
	}
	if i.closedStreams&(1<<fd) != 0 {
		return fs.ErrClosed
	}
	return nil
}

func (i *Instance) readStream(fd int, p []byte) (int, error) {
	if fd != 0 {
		return 0, fs.ErrInvalid
	}
	if i.process == nil || i.process.stdin == nil {
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	return i.process.stdin.Read(p)
}

func (i *Instance) writeStream(fd int, p []byte) (int, error) {
	if fd != 1 && fd != 2 {
		return 0, fs.ErrInvalid
	}
	if i.process == nil || i.process.output[fd-1] == nil {
		return len(p), nil
	}
	n, err := i.process.output[fd-1].Write(p)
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

// Use the same native call signature as an explicit binding, so an image
// can be relinked without embedding a host's environment in the program.
var processGetenv = NewInstanceFunc(func(string) string { return "" })

func (s *processState) lookup(key string) (string, bool) {
	if s != nil && s.lookupEnv != nil {
		if v, ok := s.lookupEnv(key); ok {
			return v, true
		}
	}
	return "", false
}

func (i *Instance) getenv(key string) string {
	if p := i.process; p != nil && p.getenv != nil {
		return p.getenv(key)
	}
	if v, ok := i.env[key]; ok {
		return v
	}
	v, _ := i.process.lookup(key)
	return v
}

func (q *querySet) bindProcess() {
	q.function("os.initialState", (func() ([]string, map[string]string))(nil), func(i *Instance, r []Slot) {
		var args []string
		var env map[string]string
		if state := i.process; state != nil {
			args, env = state.args, state.env
		}
		if args == nil {
			args = []string{"main"}
		}
		if env == nil {
			env = make(map[string]string)
		}
		// Keep the live VM map after RunInit releases the startup snapshot.
		i.env = env
		r[0], r[1] = Strings(args).slot, MapValue(env).slot
	})

	q.function("os.lookupEnv", (func(string) (string, bool))(nil), func(i *Instance, r []Slot) {
		value, ok := i.process.lookup(r[0].Text())
		r[0], r[1] = vm.Str(value), vm.Boolean(ok)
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
			i.closedStreams |= 1 << fd
		}
		r[0] = Slot{X: err}
	})
}
