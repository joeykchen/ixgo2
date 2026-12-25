package image_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageSequences(t *testing.T) {
	p := ixgotest.Compile(t, `
 type Item struct{N int}
 func run()int{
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
	ixgotest.CheckScheduled(t, p, 46)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		ixgotest.CheckScheduled(t, p, 46)
	}
}

func TestDirectSliceOperations(t *testing.T) {
	for _, tc := range []struct{ elem, value string }{
		{"int", "-17"}, {"float64", "1.5"}, {"byte", "255"}, {"rune", "'界'"},
		{"bool", "true"}, {"string", `"abc"`}, {"any", "42"},
	} {
		t.Run(tc.elem, func(t *testing.T) {
			p := ixgotest.Compile(t, fmt.Sprintf(`
            func run() bool {
                var s []%[1]s
                if s != nil || cap(s) != 0 || make([]%[1]s,0) == nil { return false }
                s = make([]%[1]s, 1, 3)
                s = append(s, %[2]s)
                s[0] = s[1]
                return s != nil && cap(s) == 3 && len(s) == 2 && s[0] == %[2]s
            }`, tc.elem, tc.value), nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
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
