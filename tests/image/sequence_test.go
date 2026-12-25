package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageSequences(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Item struct{N int}
 func Run()int{
 b:=[]byte("000")
 n:=copy(b,"1234")
 b=append(b,"ab"...)
 a:=[]int{2,3}
 a=append(a,4,5)
 a=append(a,a[:2]...)
 copy(a[1:],a[:3])
 clear(a[2:4])
 c:=[]Item{{10},{20}}
 c=append(c,c...)
 c[0].N=7
 clear(c[1:2])
 if string(b)!="123ab"||c[1].N!=0||c[2].N!=10||a[1]!=2||a[2]!=0||cap(a[1:2:3])!=2{return 0}
 return n+len(a)+c[0].N+c[2].N+c[3].N
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		got := ixgotest.Run(t, p, "Run").Int()
		if got != 46 {
			t.Fatal(got)
		}
	}
}

func BenchmarkSliceDispatch(b *testing.B) {
	p := ixgotest.Compile(b, `
	var data = make([]int, 1024)
	func sum() int {
		n:=0
		for i:=0;i<len(data);i++{ data[i]=i; n+=data[i] }
		return n
	}`, nil)
	f := ixgotest.Func(b, p, "sum")
	b.ReportAllocs()
	for b.Loop() {
		if v, err := f.Call(); err != nil || v.Int() != 523776 {
			b.Fatal(v, err)
		}
	}
}
