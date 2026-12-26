package stdlib_test

import (
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"strings"
	"testing"
)

func TestByteOperations(t *testing.T) {
	p := ixgotest.Compile(t, `import ("bytes";"strings")
func run() bool {
 equal,compare,index:=bytes.Equal,bytes.Compare,strings.IndexByte
 data:=[]byte{0,255,128,1}
 return equal(nil,[]byte{}) && !equal(data[:1],nil) && compare(nil,nil)==0 &&
    compare(data[1:3],data[2:])>0 && compare(data[:1],data[:2])<0 &&
    bytes.IndexByte(nil,0)==-1 && bytes.IndexByte(data[1:],128)==1 &&
    index(string(data),255)==1 && index("",0)==-1
 }`, nil)
	ixgotest.CheckRun(t, p)
	ixgotest.CheckRun(t, ixgotest.RoundTrip(t, p))
}

const searchScript = `import("bytes";"strings")
func search(a,b []byte,s string)bool {
 return bytes.Equal(a,b) && bytes.Compare(a,b)==0 && strings.IndexByte(s, 'x')<0
}`

func searchArgs(n int) []x.Value {
	return []x.Value{x.Bytes(make([]byte, n)), x.Bytes(make([]byte, n)), x.String(strings.Repeat("a", n))}
}
func TestLargeByteSearch(t *testing.T) {
	p := ixgotest.Compile(t, searchScript, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		if !ixgotest.Run(t, program, "search", searchArgs(128<<10)...).Bool() {
			t.Fatal("bad comparison")
		}
	}
}
func BenchmarkByteSearch(b *testing.B) {
	f := ixgotest.Func(b, ixgotest.Compile(b, searchScript, nil), "search")
	args := searchArgs(128 << 10)
	b.ReportAllocs()
	for b.Loop() {
		if v, err := f.Call(args...); err != nil || !v.Bool() {
			b.Fatal(v, err)
		}
	}
}
