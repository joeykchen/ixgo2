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

func TestImageStreamArguments(t *testing.T) {
	p := ixgotest.Compile(t, `import "io"
 type Source interface{Read([]byte)(int,error)}
 type Other interface{Read([]byte)int}
 func read(n int,r Source,p []byte)(int,error){return r.Read(p[:n])}
 func one(r io.ByteReader)(byte,error){return r.ReadByte()}
 func all(r io.Reader)([]byte,error){return io.ReadAll(r)}
 func output(w io.Writer,s io.StringWriter)int{
 a,_:=w.Write([]byte("水"));b,_:=s.WriteString("!");return a+b
 }
 func empty(r io.Reader)bool{return r==nil}
 func wrong(r Other){}
 `, nil)
	for range 2 {
		var err error
		p, err = x.LoadBytecode(ixgotest.Marshal(t, p))
		if err != nil {
			t.Fatal(err)
		}
		i := ixgotest.New(t, p)
		if _, e := i.Bind("wrong"); e == nil {
			t.Fatal("wrong signature")
		}
		r := x.Any(strings.NewReader("abc"))
		if v := ixgotest.Invoke(t, i, "one", r).Results(); v[0].Byte() != 'a' || v[1].Interface() != nil {
			t.Fatal(v)
		}
		if v := ixgotest.Invoke(t, i, "all", r).Results(); string(v[0].Bytes()) != "bc" || v[1].Interface() != nil {
			t.Fatal(v)
		}
		var out bytes.Buffer
		if n := ixgotest.Invoke(t, i, "output", x.Any(&out), x.Any(&out)).Int(); n != 4 || out.String() != "水!" {
			t.Fatal(n, out.String())
		}
		f := ixgotest.Bind(t, i, "read")
		buf := make([]byte, 2)
		if _, err := f.Call(x.Int(2), x.Any(struct{}{}), x.Bytes(buf)); err == nil {
			t.Fatal("wrong interface")
		}
		tail := errors.New("EOF")
		if v := ixgotest.Call(t, f, x.Int(2), x.Any(&hostTail{tail}), x.Bytes(buf)).Results(); v[0].Int() != 2 || v[1].Interface() != tail || string(buf) != "xy" {
			t.Fatal(v, buf)
		}
		var typed *hostTail
		if !ixgotest.Invoke(t, i, "empty", x.Any(nil)).Bool() || ixgotest.Invoke(t, i, "empty", x.Any(typed)).Bool() {
			t.Fatal("typed nil")
		}
		if v := ixgotest.Call(t, f, x.Int(2), x.Any(typed), x.Bytes(buf)).Results(); v[0].Int() != 0 || v[1].Interface() != io.EOF {
			t.Fatal(v)
		}
	}
}
