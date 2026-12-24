package host

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"testing"
)

func TestBuiltinPrinter(t *testing.T) {
	var buf bytes.Buffer
	s, m, ch := make([]byte, 1, 2), map[int]int{}, make(chan int)
	BuiltinPrinter(&buf, false)(1, 2)
	BuiltinPrinter(&buf, true)(nil, s, m, ch)
	token := func(v any) uintptr { return AddressToken(reflect.ValueOf(v).Pointer()) }
	if want := fmt.Sprintf("12(0x0,0x0) [1/2]%#x %#x %#x\n", token(s), token(m), token(ch)); buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
	if nilWords, channelWords := InterfaceWords(nil), InterfaceWords(ch); nilWords != "(0x0,0x0)" || channelWords != InterfaceWords(ch) {
		t.Fatal(nilWords, channelWords)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestBuiltinPrinterWriteFailure(t *testing.T) {
	defer func() {
		if err := recover(); err != io.ErrClosedPipe {
			t.Fatal(err)
		}
	}()
	BuiltinPrinter(brokenWriter{}, true)("fail")
}
