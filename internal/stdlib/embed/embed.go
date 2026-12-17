// Package embed exposes files captured by the compiler.
package embed

type FS struct{ tree any }

var readFile func(any, string) ([]byte, error)

func (f FS) ReadFile(name string) ([]byte, error) { return readFile(f.tree, name) }
