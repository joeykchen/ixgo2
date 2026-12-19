package host

import (
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"reflect"
	"strings"
)

// Preserve the two-word print format without exposing process addresses.
// The tokens are display-only and cannot be converted to VM pointers.
var printSeed = maphash.MakeSeed()

// InterfaceWords formats an interface value as two opaque display tokens.
func InterfaceWords(v any) string {
	words := reflect.ValueOf(&v).Elem().InterfaceData()
	for j, w := range words {
		if w != 0 {
			words[j] = uintptr(maphash.Comparable(printSeed, w))
		}
	}
	return fmt.Sprintf("(%#x,%#x)", words[0], words[1])
}

// BuiltinPrinter formats Go print or println arguments and propagates write failures.
func BuiltinPrinter(out io.Writer, line bool) func(...any) {
	if out == nil {
		out = os.Stdout
	}
	return func(args ...any) {
		var buf strings.Builder
		for i, arg := range args {
			if i > 0 && line {
				buf.WriteByte(' ')
			}
			v := reflect.ValueOf(arg)
			switch v.Kind() {
			case reflect.Invalid:
				buf.WriteString("(0x0,0x0)")
			case reflect.Slice:
				fmt.Fprintf(&buf, "[%d/%d]%p", v.Len(), v.Cap(), arg)
			case reflect.Map, reflect.Chan:
				fmt.Fprintf(&buf, "%p", arg)
			default:
				fmt.Fprint(&buf, arg)
			}
		}
		if line {
			buf.WriteByte('\n')
		}
		if _, err := io.WriteString(out, buf.String()); err != nil {
			panic(err)
		}
	}
}
