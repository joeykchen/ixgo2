package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestImageRecordZeroes(t *testing.T) {
	p := ixgotest.Compile(t, `type Row struct{ A [2]int; P *int }
 func f()int{
    var a,b [2]Row
    a[0].A[1]=40
    c:=make(chan Row,1)
    c<-a[0]
    close(c)
    live:=<-c
    zero,ok:=<-c
    if ok||zero.P!=nil||zero.A[1]!=0 { return -1 }
    zero.A[1]=2
    select {
    case next:=<-c:
        return live.A[1]+zero.A[1]+next.A[1]+b[0].A[1]
    }
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		f := ixgotest.Func(t, p, "f")
		for range 2 {
			if n := ixgotest.Call(t, f).Int(); n != 42 {
				t.Fatal(n)
			}
		}
	}
}
