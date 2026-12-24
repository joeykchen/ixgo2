package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReadAll(t *testing.T) {
	p := ixgotest.Compile(t, `
        import ("io"; "strings"; "errors")
        type Wrapped struct{ *strings.Reader; Pad [5]int64 }
        type Final struct{ err error }
        func (r *Final) Read(p []byte)(int,error){
            if r==nil {return 0,io.EOF}
            return copy(p,"tail"),r.err
        }
        func run() bool {
            all:=io.ReadAll
            text:=strings.Repeat("xyz",1000)
            for _,r:=range []io.Reader{
                Wrapped{Reader:strings.NewReader(text)},
                &Wrapped{Reader:strings.NewReader(text)},
            } {
                data,err:=all(r)
                if err!=nil||string(data)!=text{return false}
            }
            var empty *Final
            data,err:=all(empty)
            if err!=nil || data==nil || len(data)!=0 {return false}
            data,err=all(&Final{io.EOF})
            if err!=nil || string(data)!="tail" {return false}
            stop:=errors.New("EOF")
            data,err=all(&Final{stop})
            return err==stop && string(data)=="tail"
        }
    `, nil)
	f := ixgotest.Func(t, p, "run")
	for _, budget := range []int{1, x.DefaultBudget} {
		f.Budget = budget
		v, err := f.Call()
		for n := 0; n < 10000 && err == x.ErrBudget; n++ {
			v, err = f.Resume()
		}
		if err != nil || !v.Bool() {
			t.Fatalf("budget=%d: %v, %v", budget, v, err)
		}
	}
}

func TestReadAllBudget(t *testing.T) {
	p := ixgotest.Compile(t, `
        import "io"
        type Retry struct{}
        var calls int
        var wait bool
        func (Retry) Read(p []byte)(int,error){
            calls++
            if wait {return 0,nil}
            return copy(p,"ok"),io.EOF
        }
        func run(block bool) string{
            wait=block
            data,err:=io.ReadAll(Retry{})
            if err!=nil {panic(err)}
            return string(data)
        }
    `, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	f.Budget = 128
	if _, err := f.Call(x.Bool(true)); err != x.ErrBudget {
		t.Fatal("initial budget", err)
	}
	before, _ := i.Global("calls")
	if _, err := f.Resume(); err != x.ErrBudget {
		t.Fatal("resume budget", err)
	}
	after, _ := i.Global("calls")
	if before.Int() < 1 || after.Int() <= before.Int() {
		t.Fatal("retry did not advance")
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Resume(); err != x.ErrIdle {
		t.Fatal("resume after cancellation", err)
	}
	if got := ixgotest.Call(t, f, x.Bool(false)).Text(); got != "ok" {
		t.Fatal(got)
	}
}

func TestReadAtLeast(t *testing.T) {
	p := ixgotest.Compile(t, `import ("io"; "strings")
	type chunks struct{ calls int }
	func (c *chunks) Read(p []byte) (int, error) {
		c.calls++
		p[0] = 'x'
		if c.calls == 2 { return 1, io.EOF }
		return 1, nil
	}
	func run() bool {
		buf := make([]byte, 2)
		if n, err := io.ReadAtLeast(nil, buf, 3); n != 0 || err != io.ErrShortBuffer { return false }
		if n, err := io.ReadFull(nil, nil); n != 0 || err != nil { return false }
		if n, err := io.ReadFull(strings.NewReader(""), buf); n != 0 || err != io.EOF { return false }
		if n, err := io.ReadFull(strings.NewReader("x"), buf); n != 1 || err != io.ErrUnexpectedEOF { return false }
		n, err := io.ReadFull(new(chunks), buf)
		return n == 2 && err == nil && string(buf) == "xx"
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
