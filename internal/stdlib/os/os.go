// Package os gives each script instance its own arguments, environment and
// standard stream identities. None are inherited from the host process.
package os

import "sync"

type File struct{ *file }
type file struct{ _ byte } // non-zero size gives each stream a distinct address

var (
	Stdin  = &File{new(file)}
	Stdout = &File{new(file)}
	Stderr = &File{new(file)}
	Args   = []string{"main"}

	// Keep Environ's snapshot consistent across script scheduler turns.
	envMu sync.Mutex
	env   = make(map[string]string)
)

func Getenv(key string) string {
	value, _ := LookupEnv(key)
	return value
}

func LookupEnv(key string) (string, bool) {
	envMu.Lock()
	defer envMu.Unlock()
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
	envMu.Lock()
	defer envMu.Unlock()
	env[key] = value
	return nil
}

func Unsetenv(key string) error {
	envMu.Lock()
	defer envMu.Unlock()
	delete(env, key)
	return nil
}

func Clearenv() {
	envMu.Lock()
	defer envMu.Unlock()
	clear(env)
}

func Environ() []string {
	envMu.Lock()
	defer envMu.Unlock()
	entries := make([]string, 0, len(env))
	for key, value := range env {
		entries = append(entries, key+"="+value)
	}
	return entries
}
