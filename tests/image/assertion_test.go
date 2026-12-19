package image_test

import (
	"bytes"
	"errors"
	"go/constant"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageAssertions(t *testing.T) {
	p := ixgotest.Compile(t, `import ("io";"go/constant")
 func checks(x any) int {
    n:=0
    if _,ok:=x.(error);ok{n+=1}
    if _,ok:=x.(interface{Error()string});ok{n+=2}
    if _,ok:=x.(io.Reader);ok{n+=4}
    if _,ok:=x.(interface{String()string});ok{n+=8}
    if _,ok:=x.(constant.Value);ok{n+=16}
    return n
 }
 func typed()bool{
    var a *int
    var b *any
    var i any=a
    var j any=b
    p,ok:=i.(*int)
    _,bad:=i.(*any)
    q,other:=j.(*any)
    return i!=nil&&j!=nil&&ok&&!bad&&other&&p==nil&&q==nil
 }`, nil)
	for range 2 {
		p = ixgotest.RoundTrip(t, p)
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "checks")
		for _, tc := range []struct {
			x    any
			want int
		}{
			{nil, 0}, {false, 0}, {errors.New("e"), 3}, {&bytes.Buffer{}, 12}, {constant.MakeInt64(5), 24},
		} {
			if got := ixgotest.Call(t, f, x.Any(tc.x)).Int(); got != tc.want {
				t.Errorf("%T: got %d, want %d", tc.x, got, tc.want)
			}
		}
		if !ixgotest.Invoke(t, i, "typed").Bool() {
			t.Fatal("typed nil lost its identity")
		}
	}
}
