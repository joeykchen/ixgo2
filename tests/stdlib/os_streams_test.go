package stdlib_test

import (
	"bytes"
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
