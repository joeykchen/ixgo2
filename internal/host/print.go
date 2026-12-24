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

// AddressToken displays comparable pointer identities without retaining them
// or exposing their storage addresses. Zero stands for nil.
func AddressToken[T comparable](key T) uintptr {
	var zero T
	if key == zero {
		return 0
	}
	return max(1, uintptr(maphash.Comparable(printSeed, key)))
}

// InterfaceWords formats an interface value as two opaque display tokens.
func InterfaceWords(v any) string {
	words := reflect.ValueOf(&v).Elem().InterfaceData()
	return fmt.Sprintf("(%#x,%#x)", AddressToken(words[0]), AddressToken(words[1]))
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
				fmt.Fprintf(&buf, "[%d/%d]", v.Len(), v.Cap())
				fallthrough
			case reflect.Map, reflect.Chan:
				fmt.Fprintf(&buf, "%#x", AddressToken(v.Pointer()))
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
