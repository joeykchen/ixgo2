// Package stdlib holds the Go source compiled on demand for script imports.
// It has no dependency on the interpreter or its native host adapters.
package stdlib

import (
	"embed"
	"sync"
)

//go:embed */*.go sync/atomic/atomic.go
var files embed.FS

// Keep the list of script-visible packages explicit. Loading an archive or
// checking a reserved name does not require materializing the sources.
var sources = map[string]func() string{
	"bytes":         source("bytes/bytes.go"),
	"context":       source("context/context.go"),
	"embed":         source("embed/embed.go"),
	"errors":        source("errors/errors.go"),
	"fmt":           source("fmt/fmt.go"),
	"hash/maphash":  source("maphash/maphash.go"),
	"io":            source("io/io.go"),
	"iter":          source("iter/iter.go"),
	"log":           source("log/log.go"),
	"math/rand/v2":  source("rand/rand.go"),
	"os":            source("os/os.go"),
	"reflect":       source("reflect/reflect.go"),
	"runtime":       source("runtime/runtime.go"),
	"runtime/debug": source("debug/debug.go"),
	"strings":       source("strings/strings.go"),
	"sync":          source("sync/sync.go"),
	"sync/atomic":   source("sync/atomic/atomic.go"),
	"time":          source("time/time.go"),
	"unique":        source("unique/unique.go"),
	"weak":          source("weak/weak.go"),
}

func source(file string) func() string {
	return sync.OnceValue(func() string {
		data, err := files.ReadFile(file)
		if err != nil {
			panic(err)
		}
		return string(data)
	})
}

// Source returns the default source for path, or an empty string.
func Source(path string) string {
	if load := sources[path]; load != nil {
		return load()
	}
	return ""
}

// Reserved reports whether the interpreter owns the script source for path.
// Script extensions of the host packages below are replaceable.
func Reserved(path string) bool {
	return path != "errors" && path != "log" && path != "fmt" && path != "reflect" && sources[path] != nil
}
