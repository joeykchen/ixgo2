// Package os gives each script instance its own arguments, environment and
// standard stream identities. None are inherited from the host process.
package os

var acquire func(*chan bool, bool) bool

type File struct{ *file }
type file struct{ _ byte } // non-zero size gives each stream a distinct address

var (
	Stdin  = &File{new(file)}
	Stdout = &File{new(file)}
	Stderr = &File{new(file)}
	Args   = []string{"main"}

	// Keep Environ's snapshot consistent across script scheduler turns.
	envMu chan bool
	env   = make(map[string]string)
)

func Getenv(key string) string {
	value, _ := LookupEnv(key)
	return value
}

func LookupEnv(key string) (string, bool) {
	acquire(&envMu, false)
	value, ok := env[key]
	return value, ok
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
