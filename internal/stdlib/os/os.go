// Package os gives scripts isolated standard stream identities. No file
// descriptor, path or operation on the host's files is exposed.
package os

type File struct{ *file }
type file struct{ _ byte } // non-zero size gives each stream a distinct address

var (
	Stdin  = &File{new(file)}
	Stdout = &File{new(file)}
	Stderr = &File{new(file)}
)
