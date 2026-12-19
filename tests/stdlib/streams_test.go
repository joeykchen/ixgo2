package stdlib_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type hostTail struct{ err error }

func (r *hostTail) Read(p []byte) (int, error) {
	if r == nil {
		return 0, io.EOF
	}
	return copy(p, "xy"), r.err
}

func TestStreamHostArguments(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `import "io"
 type Similar interface{Read([]byte)(int,error)}
 type Different interface{Read([]byte)int}
 func first(r io.Reader,p []byte)(int,error){return r.Read(p)}
 func value(r Similar,p []byte)(int,error){read:=r.Read;return read(p)}
 func all(r io.Reader)([]byte,error){return io.ReadAll(r)}
 func one(r io.ByteReader)(byte,error){return r.ReadByte()}
 func write(w io.Writer, p []byte)(int,error){return w.Write(p)}
 func text(w io.StringWriter,s string)(int,error){return w.WriteString(s)}
 func check(v any) bool{_,ok:=v.(io.Reader);return ok}
 func isNil(r io.Reader) bool{return r==nil}
 func wrong(v Different)int{return v.Read(nil)}`, nil))
	err := errors.New("stop")
	for _, name := range []string{"first", "value"} {
		f := ixgotest.Bind(t, i, name)
		buf := make([]byte, 2)
		v := ixgotest.Call(t, f, x.Any(&hostTail{err}), x.Bytes(buf)).Results()
		if v[0].Int() != 2 || v[1].Interface() != err || string(buf) != "xy" {
			t.Fatal(name, v, buf)
		}
		if _, e := f.Call(x.Any(struct{}{}), x.Bytes(buf)); e == nil {
			t.Fatal("wrong argument")
		}
		if !ixgotest.Invoke(t, i, "isNil", x.Any(nil)).Bool() || ixgotest.Invoke(t, i, "isNil", x.Any((*hostTail)(nil))).Bool() {
			t.Fatal("typed nil")
		}
		v = ixgotest.Call(t, f, x.Any((*hostTail)(nil)), x.Bytes(buf)).Results()
		if v[0].Int() != 0 || v[1].Interface() != io.EOF {
			t.Fatal(v)
		}
	}
	if _, err := i.Bind("wrong"); err == nil {
		t.Fatal("unsupported method signature")
	}
	if !ixgotest.Invoke(t, i, "check", x.Any(strings.NewReader("x"))).Bool() || ixgotest.Invoke(t, i, "check", x.Any(1)).Bool() {
		t.Fatal("assertion")
	}
	r := x.Any(strings.NewReader("abc"))
	if v := ixgotest.Invoke(t, i, "one", r).Results(); v[0].Byte() != 'a' || v[1].Interface() != nil {
		t.Fatal(v)
	}
	if v := ixgotest.Invoke(t, i, "all", r).Results(); string(v[0].Bytes()) != "bc" || v[1].Interface() != nil {
		t.Fatal(v)
	}
	var out bytes.Buffer
	if v := ixgotest.Invoke(t, i, "write", x.Any(&out), x.Bytes([]byte("猫"))).Results(); v[0].Int() != 3 || v[1].Interface() != nil {
		t.Fatal(v)
	}
	if v := ixgotest.Invoke(t, i, "text", x.Any(&out), x.String("!")).Results(); v[0].Int() != 1 || v[1].Interface() != nil || out.String() != "猫!" {
		t.Fatal(v, out.String())
	}
}
