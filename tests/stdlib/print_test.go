package stdlib_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestPrintBindings(t *testing.T) {
	var buf bytes.Buffer
	p := ixgotest.Compile(t, `import "fmt"
        func init(){print(1,2);println(true,"x")}
        func run(){var s []int;println(s); fmt.Println(s);fmt.Print(1,2); var v interface{M()}; println(v)}`, x.PrintBindings(&buf))
	ixgotest.Run(t, p, "run")
	if got, want := buf.String(), "12true x\n[0/0]0x0\n[]\n1 2(0x0,0x0)\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPrintNilFunction(t *testing.T) {
	var out bytes.Buffer
	ixgotest.CheckBoundString(t, `
	import "fmt"
	func run() string {
		var f func()
		defer println(f)
		print(f, "/")
		s := fmt.Sprint(f)
		f = func() {}
		return s
	}`, x.PrintBindings(&out), "<nil>")
	if got := out.String(); got != "0x0/0x0\n0x0/0x0\n" {
		t.Fatalf("nil function output = %q", got)
	}
}

func TestPrintBindingsRespectShadowing(t *testing.T) {
	var buf bytes.Buffer
	p := ixgotest.Compile(t, `import "fmt"
		func print(x int) int { return x + 1 }
		func run() {
			defer println("last")
			println(print(3))
			println := func(s string) { fmt.Print("local ", s) }
			println("first ")
		}`, x.PrintBindings(&buf))
	ixgotest.Run(t, p, "run")
	if got := buf.String(); got != "4\nlocal first last\n" {
		t.Fatalf("unexpected output %q", got)
	}
}

func TestFormattedWriteResults(t *testing.T) {
	var buf bytes.Buffer
	p := ixgotest.Compile(t, `import "fmt"
		func pair()(string,int){return "%02d",3}
		func run()int {
			defer fmt.Printf("/%d",8)
			a,e:=fmt.Printf(pair())
			b,f:=fmt.Println("中")
			args:=[]any{"a",1}
			c,g:=fmt.Printf("%s%d",args...)
			if e!=nil || f!=nil || g!=nil{return -1}
			return a+b+c
		}`, x.PrintBindings(&buf))
	got := ixgotest.Run(t, p, "run").Int()
	if got != 8 || buf.String() != "03中\na1/8" {
		t.Fatalf("wrote %d: %q", got, buf.String())
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return 1, io.ErrShortWrite }
func TestFormattedWriteError(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt"
		func run()string { n,e:=fmt.Print("abc");if n!=1 || e==nil{return "lost error"};return e.Error() }`, x.PrintBindings(shortWriter{}))
	if got := ixgotest.Run(t, p, "run").Text(); got != io.ErrShortWrite.Error() {
		t.Fatal(got)
	}
}

func TestPrintfTypeArguments(t *testing.T) {
	const source = `
    import "fmt"
    type T struct{}
    func(T) String() string { panic("%T must not call String") }
    func show[A any](v any)int{
        n,err:=fmt.Printf("%T, %T, %v, %T",v,(*A)(nil),"info",T{})
        if err!=nil{panic(err)}
        return n
    }
    func run()int{return show[int]("data")}
    `
	ixgotest.Compile(t, source, nil)
	var out bytes.Buffer
	p := ixgotest.Compile(t, source, x.PrintBindings(&out))
	n := ixgotest.Run(t, p, "run").Int()
	if got := out.String(); got != "string, *int, info, main.T" || n != len(got) {
		t.Fatalf("wrote %d: %q", n, got)
	}
}
