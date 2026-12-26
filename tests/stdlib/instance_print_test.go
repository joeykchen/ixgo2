package stdlib_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInstancePrintOutput(t *testing.T) {
	const src = `import ("fmt";"os")
    type label int
    func (v label) String() string { return "label" }
    func init() { print("init:"); fmt.Print("ready/") }
    func run(name string) int {
        defer println("done")
        defer fmt.Printf("(%s)",name)
        println(name, 42)
        fmt.Println("fmt",name)
        fmt.Fprint(os.Stdout,"file/")
        fmt.Fprintln(os.Stderr,"error",name)
        printf := fmt.Printf
        args:=[]any{name,label(3)}
        n, err := printf("%s:%v", args...)
        if err!=nil {panic(err)}
        return n
    }`
	var fallback bytes.Buffer
	for _, bindings := range []x.Bindings{nil, x.PrintBindings(&fallback)} {
		p := ixgotest.Compile(t, src, bindings)
		for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
			t.Run("shared program", func(t *testing.T) {
				for _, name := range []string{"one", "two", "three"} {
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						var out, diag bytes.Buffer
						i, err := prog.NewWithConfig(x.InstanceConfig{PrintToStdout: true, Stdout: &out, Stderr: &diag})
						if err != nil {
							t.Fatal(err)
						}
						n := ixgotest.Invoke(t, i, "run", x.String(name)).Int()
						want := "init:ready/" + name + " 42\nfmt " + name + "\nfile/" + name + ":label(" + name + ")done\n"
						if got := out.String(); got != want || diag.String() != "error "+name+"\n" || n != len(name+":label") {
							t.Fatalf("stdout %q, stderr %q, count %d", got, diag.String(), n)
						}
					})
				}
			})
		}
	}
	if fallback.Len() != 0 {
		t.Fatalf("leaked output: %q", fallback.String())
	}
}

func TestInstancePrintOverrides(t *testing.T) {
	var out, custom, fallback bytes.Buffer
	bindings := x.PrintAnyBindings(&fallback)
	bindings["visit"] = func(cb func()) { cb() }
	bindings["fmt.Print"] = func(args ...any) (int, error) { return fmt.Fprint(&custom, args...) }
	bindings["fmt.Printf"] = func(format string, args ...any) (int, error) { return fmt.Fprintf(&custom, format, args...) }
	p := ixgotest.Compile(t, `import "fmt"
    type Pair struct{ A,B int }
    func print(n int) int {return n+1}
    func run()int{
        visit(func(){ println(Pair{1,2},print(3)) })
        f:=fmt.Print
        f("custom")
        fmt.Print("/")
        printf:=fmt.Printf
        n,_:=printf("%d",42)
        return n
    }`, bindings)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		out.Reset()
		custom.Reset()
		i, err := prog.NewWithConfig(x.InstanceConfig{PrintToStdout: true, Stdout: &out})
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "run").Int(); got != 2 || custom.String() != "custom/42" || out.String() != "{1 2} 4\n" || fallback.Len() != 0 {
			t.Fatalf("got %d, custom %q, stdout %q, fallback %q", got, custom.String(), out.String(), fallback.String())
		}
	}
}

func TestInstancePrintErrors(t *testing.T) {
	p := ixgotest.Compile(t, `import ("fmt";"io";"os")
    func run()bool{
        n,err:=fmt.Print("abc")
        if n!=1 || err!=io.ErrShortWrite{return false}
        if os.Stdout.Close()!=nil{return false}
        n,err=fmt.Println("closed")
        return n==0 && err==os.ErrClosed
    }
    func fail(){println("closed")}
    func discard()bool{n,err:=fmt.Printf("lost"); return n==4 && err==nil}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i, err := prog.NewWithConfig(x.InstanceConfig{PrintToStdout: true, Stdout: partialStreamWriter{}})
		if err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Invoke(t, i, "run").Bool() {
			t.Fatal("lost write error")
		}
		if _, err := i.CallOnce("fail"); err == nil {
			t.Fatal("expected print failure after close")
		}
		j, err := prog.NewWithConfig(x.InstanceConfig{PrintToStdout: true})
		if err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Invoke(t, j, "discard").Bool() {
			t.Fatal("close leaked to another instance")
		}
	}
}
