package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReader(t *testing.T) {
	p := ixgotest.Compile(t, `import("io";"strings")
	func run()bool{
		r:=strings.NewReader(strings.ToUpper("abc"))
		var b io.ByteReader=r
		if n,e:=r.Read(nil);n!=0||e!=nil{return false}
		v,e:=b.ReadByte()
		if v!='A'||e!=nil||r.Size()!=3||r.Len()!=2{return false}
		r.Reset("xy")
		p:=make([]byte,4)
		if n,e:=r.Read(p);n!=2||e!=nil||string(p[:n])!="xy"{return false}
		if _,e:=b.ReadByte();e!=io.EOF{return false}
		n,e:=r.Read(nil)
		return n==0&&e==io.EOF
	}`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("reader state")
	}
}
