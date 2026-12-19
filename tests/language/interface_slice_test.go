package language_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInterfaceSlices(t *testing.T) {
	p := ixgotest.Compile(t, `
    import ("io"; "strings"; "errors")
    type Wrapped struct{ *strings.Reader; Extra [3]int64 }
    type Count interface{ Len() int }
    func collect(rs ...io.Reader) []io.Reader { return rs }
    func run() bool {
        var ptr *strings.Reader
        w:=Wrapped{Reader:strings.NewReader("a")}
        r:=[]io.Reader{w,ptr,nil}
        w.Reader=nil
        if r[0].(Count).Len()!=1 || r[1]==nil || r[1].(*strings.Reader)!=nil || r[2]!=nil { return false }
        if _,ok:=r[0].(*Wrapped);ok{return false}
        if _,ok:=r[2].(io.Reader);ok{return false}
        r[1]=strings.NewReader("b")
        p:=&r[2]
        *p=&Wrapped{Reader:strings.NewReader("c")}
        r=append(r,strings.NewReader("d"),Wrapped{Reader:strings.NewReader("e")})
        s:=make([]io.Reader,len(r),8)
        copy(s,r)
        clear(r)
        if r[0]!=nil || collect()!=nil {return false}
        s=append(s,collect(strings.NewReader("f"),s[1])...)
        var b []byte
        for _,rd:=range s {
            buf:=make([]byte,1)
            n,err:=rd.Read(buf)
            if err==nil { b=append(b,buf[:n]...) } else if err!=io.EOF { return false }
        }
        return string(b)=="abcdef"
    }
    func identity() bool {
        var r any=[]io.Reader(nil)
        if r==nil||r.([]io.Reader)!=nil{return false}
        if _,ok:=r.([]any);ok{return false}
        if _,ok:=r.([]Count);ok{return false}
        if _,ok:=r.([]*strings.Reader);ok{return false}
        e:=[]error{nil,io.EOF,errors.New("x")}
        return e[0]==nil && e[1]==io.EOF && e[2].Error()=="x"
    }
 `, nil)
	i := ixgotest.New(t, p)
	for _, name := range []string{"run", "identity"} {
		f := ixgotest.Bind(t, i, name)
		for _, budget := range []int{1, x.DefaultBudget} {
			f.Budget = budget
			got, err := f.Call()
			for n := 0; n < 10000 && err == x.ErrBudget; n++ {
				got, err = f.Resume()
			}
			if err != nil || !got.Bool() {
				t.Fatalf("%s budget=%d: %v, %v", name, budget, got, err)
			}
		}
	}
}

func TestInterfaceSliceOwnership(t *testing.T) {
	p := ixgotest.Compile(t, `import ("io";"strings")
 var readers=[]io.Reader{strings.NewReader("hi")}
 func expose() any {return readers}
 func store(v []any){v[0]=readers}
 func get() []io.Reader {return readers}
 func accepts(v []any)bool{ x,ok:=v[0].([]io.Reader);return ok&&len(x)==1 }
 `, nil)
	a, b := ixgotest.New(t, p), ixgotest.New(t, p)
	if _, ok := a.Global("readers"); ok {
		t.Fatal("exposed interface storage")
	}
	if _, err := a.Bind("get"); err == nil {
		t.Fatal("exposed interface slice")
	}
	if _, err := ixgotest.Bind(t, a, "expose").Call(); err == nil {
		t.Fatal("exported interface slice via any")
	}
	opaque := x.Anys(make([]any, 1))
	ixgotest.Invoke(t, a, "store", opaque)
	if !ixgotest.Invoke(t, a, "accepts", opaque).Bool() || ixgotest.Invoke(t, b, "accepts", opaque).Bool() {
		t.Fatal("interface slice crossed instance boundary")
	}
}
