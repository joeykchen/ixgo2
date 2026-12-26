// Package os gives each script instance its own arguments, environment and
// standard streams. None are inherited from the host process.
package os

var acquire func(*any, bool) bool

type File struct{ *file }
type file struct{ fd int }

var (
	Stdin     = &File{&file{0}}
	Stdout    = &File{&file{1}}
	Stderr    = &File{&file{2}}
	Args, env = initialState()

	// Keep Environ's snapshot consistent across script scheduler turns.
	envMu any
)

func (f *File) stream() int {
	if f == nil || f.file == nil {
		return -1
	}
	return f.file.fd
}

func (f *File) Read(p []byte) (int, error)  { return readStream(f.stream(), p) }
func (f *File) Write(p []byte) (int, error) { return writeStream(f.stream(), p) }
func (f *File) Close() error                { return closeStream(f.stream()) }

func Getenv(key string) string {
	value, _ := LookupEnv(key)
	return value
}

func LookupEnv(key string) (string, bool) {
	acquire(&envMu, false)
	if value, ok := env[key]; ok {
		return value, true
	}
	return lookupEnv(key)
}

type invalidEnv struct{}

func (invalidEnv) Error() string { return "setenv: invalid argument" }

func validEnvPart(s string, isKey bool) bool {
	for i := range len(s) {
		if s[i] == 0 || isKey && s[i] == '=' {
			return false
		}
	}
	return !isKey || s != ""
}

func Setenv(key, value string) error {
	if !validEnvPart(key, true) || !validEnvPart(value, false) {
		return invalidEnv{}
	}
	acquire(&envMu, false)
	env[key] = value
	return nil
}

func Unsetenv(key string) error {
	acquire(&envMu, false)
	delete(env, key)
	return nil
}

func Clearenv() {
	acquire(&envMu, false)
	clear(env)
}

func Environ() []string {
	acquire(&envMu, false)
	entries := make([]string, 0, len(env))
	for key, value := range env {
		entries = append(entries, key+"="+value)
	}
	return entries
}
