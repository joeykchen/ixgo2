package stdlib_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInstanceStreams(t *testing.T) {
	p := ixgotest.Compile(t, `import ("fmt"; "io"; "os")
	func init(){fmt.Fprintln(os.Stderr,"ready")}
	func run() int {
		n,err:=io.Copy(os.Stdout,os.Stdin)
		if err!=nil {panic(err)}
		fmt.Fprintf(os.Stderr,"copied %d",n)
		return int(n)
	}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		var out, diag bytes.Buffer
		i, err := program.NewWithConfig(x.InstanceConfig{
			Stdin: strings.NewReader("hello"), Stdout: &out, Stderr: &diag,
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := ixgotest.Invoke(t, i, "run").Int(); n != 5 || out.String() != "hello" || diag.String() != "ready\ncopied 5" {
			t.Fatalf("copied %d, stdout %q, stderr %q", n, out.String(), diag.String())
		}
	}
}

func TestStreamDefaultsAndInvalidFiles(t *testing.T) {
	ixgotest.CheckRoundTrip(t, ixgotest.Compile(t, `import ("io";"os")
	func run()bool {
		b:=[]byte("x")
		if n,err:=os.Stdin.Read(b); n!=0||err!=io.EOF{return false}
		if n,err:=os.Stdout.Write(b); n!=1||err!=nil{return false}
		if n,err:=os.Stderr.Write(b); n!=1||err!=nil{return false}
		if _,err:=os.Stdout.Read(b);err!=os.ErrInvalid{return false}
		if _,err:=os.Stdin.Write(b);err!=os.ErrInvalid{return false}
		var zero os.File
		var empty *os.File
		for _,f:=range []*os.File{&zero, empty} {
			if _,err:=f.Write(b);err!=os.ErrInvalid{return false}
			if _,err:=f.Read(b);err!=os.ErrInvalid{return false}
			if f.Close()!=os.ErrInvalid{return false}
		}
		return true
	}`, nil), true)
}

type streamResource struct {
	bytes.Buffer
	closed bool
}

func (s *streamResource) Close() error {
	s.closed = true
	return nil
}

func TestStreamCloseIsLocal(t *testing.T) {
	p := ixgotest.Compile(t, `import ("io";"os")
	func closeFiles()bool{
		copy:=*os.Stdout
		if copy.Close()!=nil || os.Stdout.Close()!=os.ErrClosed{return false}
		if _,err:=io.WriteString(os.Stdout,"lost");err!=os.ErrClosed{return false}
		if os.Stdin.Close()!=nil{return false}
		if _,err:=os.Stdin.Read([]byte{0});err!=os.ErrClosed{return false}
		if _,err:=io.WriteString(os.Stderr,"open");err!=nil{return false}
		return os.Stderr.Close()==nil
	}
	func relay()bool{n,err:=io.Copy(os.Stdout,os.Stdin);return n==2&&err==nil}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		var input, output streamResource
		input.WriteString("ok")
		cfg := x.InstanceConfig{Stdin: &input, Stdout: &output, Stderr: &output}
		a, err := program.NewWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		b, err := program.NewWithConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Invoke(t, a, "closeFiles").Bool() || !ixgotest.Invoke(t, b, "relay").Bool() || output.String() != "openok" || input.closed || output.closed {
			t.Fatalf("output %q, closed input %v, closed output %v", output.String(), input.closed, output.closed)
		}
	}
}

type partialStreamWriter struct{}

func (partialStreamWriter) Write([]byte) (int, error) { return 1, nil }

func TestStreamErrorsAndPrintBindings(t *testing.T) {
	var printed bytes.Buffer
	bindings := x.PrintBindings(&printed)
	p := ixgotest.Compile(t, `import("os";"fmt";"io")
	func run()(int,error){
		fmt.Print("print/")
		fmt.Fprint(os.Stdout,"file")
		if n,err:=fmt.Fprintln(os.Stderr,"short");n!=1||err!=io.ErrShortWrite {panic("short write")}
		return os.Stdin.Read(make([]byte,3))
	}`, bindings)
	for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		printed.Reset()
		var out bytes.Buffer
		failure := errors.New("read failure")
		i, err := program.NewWithConfig(x.InstanceConfig{
			Stdin: &hostTail{failure}, Stdout: &out, Stderr: partialStreamWriter{},
		})
		if err != nil {
			t.Fatal(err)
		}
		got := ixgotest.Invoke(t, i, "run").Results()
		if got[0].Int() != 2 || got[1].Interface() != failure || printed.String() != "print/" || out.String() != "file" {
			t.Fatalf("read %v, print %q, stdout %q", got, printed.String(), out.String())
		}
	}
}
