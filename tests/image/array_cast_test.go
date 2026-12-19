package image_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageArrayCast(t *testing.T) {
	p := ixgotest.Compile(t, `
    type Slice []int
    type Pair [2]int
    type Ptr *Pair
    func run()bool{
        x,y:=3,5
        refs:=[]*int{&x}
        snapshot:=[1]*int(refs)
        (*[1]*int)(refs)[0]=&y
        if snapshot[0]!=&x || refs[0]!=&y{return false}
        s:=Slice{11,22,33}
        a,b:=Pair(s[1:]),Ptr(s[1:])
        b[0]++
        if a[0]!=22 || s[1]!=23 || &b[0]!=&s[1] || cap(b[:])!=2{return false}
        var empty []byte
        return (*[0]byte)(empty)==nil && (*[0]byte)([]byte{})!=nil
    }
    func short(){s:=make([]byte,1,4);_=(*[2]byte)(s)}
    `, nil)
	q := ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p))
	ixgotest.CheckRun(t, q)
	var fault *x.PanicError
	if _, err := ixgotest.Func(t, q, "short").Call(); !errors.As(err, &fault) || !strings.Contains(err.Error(), "cannot convert slice with length 1") {
		t.Fatal(err)
	}
}
