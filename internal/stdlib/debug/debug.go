// Package debug provides stack traces for script tasks.
package debug

import "runtime"

func Stack() []byte {
	const limit = 32 << 20 // VM byte slice limit
	for size := 1024; ; size *= 2 {
		buf := make([]byte, size)
		if n := runtime.Stack(buf, false); n < size || size == limit {
			return buf[:n]
		}
	}
}
