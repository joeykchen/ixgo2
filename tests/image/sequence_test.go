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

func TestBoundSliceOperands(t *testing.T) {
	p := ixgotest.Compile(t, `
	func bad(limit int) (failed bool) {
		defer func(){ failed=recover()!=nil }()
		a:=make([]int16,1,2)
		_=a[:1:limit]
		return false
	}
	func run() bool {
		var zero []int16
		if zero[:]!=nil || append(zero,zero...)!=nil { return false }
		a:=make([]int16,3,6)
		a[0],a[1],a[2]=10,20,30
		full:=a[:]
		x:=&full[1]
		full=append(full,full[2],full[0])
		copy(full[1:],full[:4])
		limited:=full[1:3:3]
		b:=append(limited,limited...)
		clear(limited)
		return cap(full)==6 && len(a)==3 && *x==0 && a[2]==0 &&
			len(b)==4 && b[0]==10 && b[3]==20 && bad(-1) && bad(3)
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestUnchangedSliceResults(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Row struct{ N int }
	func run() bool {
		var nilInts []int
		var boxed any = append(nilInts[:0:0])
		if boxed == nil || boxed.([]int) != nil { return false }
		b := append(make([]byte,0,1), ""...)
		rows := make([]Row,1,2)
		copyRows := append(append(rows), rows[1:]...)
		copyRows[0].N = 42
		if b == nil || cap(b) != 1 || rows[0].N != 42 || cap(copyRows) != 2 { return false }

		a := []int{1,2,3,4}
		s := append(a[:2:4], a[4:]...)
		s = append(s, a[1:3]...)
		if len(s) != 4 || a[2] != 2 || a[3] != 3 { return false }
		limited := a[:2:2]
		x := append(limited, 5, 6)
		x[0] = 9
		return cap(limited) == 2 && x[3] == 6 && a[0] == 1 && a[2] == 2
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
