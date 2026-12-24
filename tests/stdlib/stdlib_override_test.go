//go:build !ixgo2_noreflect

package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestStandardSourceOverride(t *testing.T) {
	b := x.Bindings{
		"strings.IndexByte":    func(string, byte) int { return 41 },
		"sync/atomic.AddInt64": func(p *int64, d int64) int64 { *p += d + 1; return *p },
	}
	ixgotest.CheckBoundString(t, `import ("strings";"sync/atomic")
	func run() string {
		f := strings.IndexByte
		var n int64
		var counter atomic.Int64
		if f("a", 'a') != 41 || atomic.AddInt64(&n, 41) != 42 || n != 42 {
			return "package function"
		}
		if counter.Add(41) != 42 || counter.Load() != 42 {
			return "typed method"
		}
		return "ok"
	}`, b, "ok")
}
