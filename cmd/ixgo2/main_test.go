package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/cmd/internal/cli"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func runTo(args []string, out *bytes.Buffer) error {
	return execute(args, os.Stdin, out, os.Stderr)
}

func TestGo(t *testing.T) {
	name := filepath.Join(t.TempDir(), "sample.go")
	if err := os.WriteFile(name, []byte(`package main
 import "fmt"
 import "math"
 func main(){fmt.Println("cos", math.Cos(0))}
 func spin(){for{}}
 `), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{name}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-func", "spin", "-budget", "20", name}); err != ixgo2.ErrBudget {
		t.Fatal(err)
	}
}

func TestXGo(t *testing.T) {
	for _, tc := range []struct{ name, source, entry, want string }{
		{"sample.xgo", `echo "value", 6*7`, "main", "value 42\n"},
		{"initialize.xgo", `package main
import "fmt"
var x = start()
func start() int {fmt.Println("var");return 1}
func init() {fmt.Println("init")}
func main() {fmt.Println("main",x)}`, "main", "var\ninit\nmain 1\n"},
		{"spread.xgo", `package main
import "fmt"
func say(v ...any){fmt.Println(v...);fmt.Println(v)}
func main(){say(1,2);say()}`, "main", "1 2\n[1 2]\n\n[]\n"},
		{"receiver.xgo", `package main
type Score int
func (s Score) read() (n int) { defer func(){ n += int(s) }(); return 1 }
func result() int { return Score(41).read() }`, "result", "42\n"},
		{"state.xgo", `package main
func result() int {
    m := map[string][]int{"x":{20,21}}
    f := func() int {return m["x"][0]+m["x"][1]}
    return f()+1
}`, "result", "42\n"},
		{"sample.gop", `echo 2+3`, "main", "5\n"},
		{"format.xgo", `import "fmt"
fmt.Print("A")
fmt.Printf(":%d", 42)
fmt.Println(fmt.Sprintf("=%d", 2+3))`, "main", "A:42=5\n"},
		{"entry.xgo", `func square(n int) int {return n*n}
func result() int {return square(5)}`, "result", "25\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(file, []byte(tc.source+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := runTo([]string{"-func", tc.entry, file}, &buf); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestCLIValidation(t *testing.T) {
	for _, args := range [][]string{{"-budget", "-1", "test.xgo"}, {"-budget", "0", "test.gop"}, {"-budget", "0", "test.go"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "-budget") {
			t.Fatalf("%q: %v", args, err)
		}
	}
	if err := run([]string{"input.txt"}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "bad.xgo")
	if err := os.WriteFile(p, []byte("echo (\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{p}); err == nil || !strings.Contains(err.Error(), "bad.xgo") {
		t.Fatal(err)
	}
}

func TestGoPackage(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"start.go":     `package main; import "fmt"; func init(){fmt.Print("init ")}; func main(){fmt.Println(twice(input))}`,
		"helper.go":    `package main; const input=21; func twice(n int)int{return n*2}`,
		"omit_test.go": "not a source",
		"omit.go":      "//go:build ignore\n\ninvalid\n",
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	main, helper := filepath.Join(dir, "start.go"), filepath.Join(dir, "helper.go")
	for _, args := range [][]string{{dir}, {main, helper}} {
		var out bytes.Buffer
		if err := runTo(args, &out); err != nil || out.String() != "init 42\n" {
			t.Fatalf("%v: %q, %v", args, out.String(), err)
		}
	}
	for _, args := range [][]string{{dir, dir}, {main, main}, {main, "test.xgo"}, {t.TempDir()}} {
		if err := run(args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestGoBudgetCoversInitialization(t *testing.T) {
	for _, init := range []string{"var x = work()", "func init(){ work() }", "func init(){}; func init(){ work() }"} {
		name := filepath.Join(t.TempDir(), "script.go")
		src := `package main
import "fmt"
func work() int {
	for i:=0; i<1000; i++ {}
	fmt.Println("done")
	return 0
}
func main(){}
` + init
		if err := os.WriteFile(name, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := runTo([]string{"-budget", "1", name}, &out)
		if !errors.Is(err, ixgo2.ErrBudget) || !strings.Contains(err.Error(), "initialization") || out.Len() != 0 {
			t.Errorf("%s under budget 1: output %q, error %v", init, out.String(), err)
		}
		out.Reset()
		if err := runTo([]string{name}, &out); err != nil || out.String() != "done\n" {
			t.Errorf("%s under default budget: output %q, error %v", init, out.String(), err)
		}
	}
}

func TestGoSourceTrees(t *testing.T) {
	files := []sourceFile{
		{"prog.go", `package main
import (
 _ "embed"
 "example.org/app/dep"
)
//go:embed label.txt
var label string
func run() string { return label+dep.Text+message+dep.Suffix }
func spin(){for{}}
`},
		{"go.mod", "module example.org/app\n"},
		{"plain.go", "//go:build !brief\n\npackage main; const message = \"done\"\n"},
		{"brief.go", "//go:build brief\n\npackage main; const message = \"ok\"\n"},
		{"dep/plain.go", "//go:build !loud\n\npackage dep; const Suffix = \"\"\n"},
		{"dep/loud.go", "//go:build loud\n\npackage dep; const Suffix = \"!\"\n"},
		{"label.txt", "root\n"},
		{"dep/pkg.go", `package dep
import (
 _ "embed"
 "fmt"
)
//go:embed label.txt
var Text string
func init(){
 for i:=0;i<10;i++{}
 fmt.Println("init")
}
`},
		{"dep/label.txt", "dependency\n"},
		{"dep/omit_test.go", "unbuildable\n"},
	}
	for _, input := range sourceTrees(t, files) {
		t.Run(filepath.Ext(input), func(t *testing.T) {
			var out bytes.Buffer
			image := filepath.Join(t.TempDir(), "out.ixb")
			if err := runTo([]string{"build", "-tags", "brief,loud", "-o", image, input}, &out); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"run", "-tags=brief loud", "-func", "run", input}, {"-func", "run", image}} {
				if err := runTo(args, &out); err != nil || out.String() != "init\nroot\ndependency\nok!\n" {
					t.Fatalf("%v: %q, %v", args, out.String(), err)
				}
				out.Reset()
			}
			if err := runTo([]string{"-func", "run", input}, &out); err != nil || out.String() != "init\nroot\ndependency\ndone\n" {
				t.Fatal(out.String(), err)
			}
			out.Reset()
			if err := runTo([]string{"-func", "run", "-budget", "1", input}, &out); !errors.Is(err, ixgo2.ErrBudget) || !strings.Contains(err.Error(), "initialization") || out.Len() != 0 {
				t.Fatalf("dependency init: output %q, error %v", out.String(), err)
			}
			if err := runTo([]string{"-func", "spin", "-budget", "1000", input}, &out); !errors.Is(err, ixgo2.ErrBudget) || out.String() != "init\n" {
				t.Fatalf("entry: output %q, error %v", out.String(), err)
			}
		})
	}
}

func TestGoArchiveValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "input.txtar")
	for _, tc := range []struct{ src, want string }{
		{"-- ../bad.go --\n", "invalid file name"},
		{"package main\n-- prog.go --\n", "duplicate file name"},
	} {
		if err := os.WriteFile(file, []byte(tc.src), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run([]string{file}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want %s", err, tc.want)
		}
	}
}

func TestExplicitFilesIgnoreBuildSelection(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "example_test.go")
	if err := os.WriteFile(file, []byte("//go:build ignore\n\npackage main; func main(){}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-tags", "other", file}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{dir}); err == nil {
		t.Fatal("directory included explicitly excluded source")
	}
}

func TestXGoBudget(t *testing.T) {
	for _, tc := range []struct{ ext, body string }{
		{".xgo", "func init(){ for i:=0; i<1000; i++ {} };func main(){println(1)}"},
		{".gop", "func main(){for i:=0; i<1000; i++ {};println(1)}"},
	} {
		file := filepath.Join(t.TempDir(), "budget"+tc.ext)
		if err := os.WriteFile(file, []byte("package main\n"+tc.body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runTo([]string{"-budget", "3", file}, &out); !errors.Is(err, ixgo2.ErrBudget) || out.Len() != 0 {
			t.Fatalf("%s: %q, %v", tc.ext, out.String(), err)
		}
		if err := runTo([]string{file}, &out); err != nil || out.String() != "1\n" {
			t.Fatalf("%s: %q, %v", tc.ext, out.String(), err)
		}
	}
}

type sourceFile struct{ name, data string }

func sourceTrees(t *testing.T, files []sourceFile) []string {
	t.Helper()
	// Directories take precedence even when their names have a script extension.
	dir := filepath.Join(t.TempDir(), "sample.xgo")
	archive := filepath.Join(t.TempDir(), "sample.txtar")
	var data strings.Builder
	for j, file := range files {
		path := filepath.Join(dir, file.name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.data), 0600); err != nil {
			t.Fatal(err)
		}
		if j != 0 || file.name != "prog.go" && file.name != "prog.xgo" {
			data.WriteString("-- " + file.name + " --\n")
		}
		data.WriteString(file.data)
	}
	if err := os.WriteFile(archive, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}

	return []string{dir, archive}
}

func TestXGoSourceTrees(t *testing.T) {
	files := []sourceFile{
		{"prog.xgo", `import "app/dep"
echo double(dep.N)
`},
		{"go.mod", "module app\n"},
		{"helper.xgo", "func double(n int) int {return n*2}\n"},
		{"dep/plain.go", "//go:build !demo\n\npackage dep;const N=10\n"},
		{"dep/demo.go", "//go:build demo\n\npackage dep;const N=21\n"},
		{"ignore_test.xgo", "invalid(\n"},
	}
	for _, input := range sourceTrees(t, files) {
		var out bytes.Buffer
		image := filepath.Join(t.TempDir(), "module.ixb")
		for _, args := range [][]string{
			{"build", "-xgo", "-tags", "demo", "-o", image, input},
			{"run", image},
			{"run", "-xgo", input},
		} {
			if err := runTo(args, &out); err != nil {
				t.Fatalf("%q: %v", args, err)
			}
		}
		if got := out.String(); got != "42\n20\n" {
			t.Errorf("%q output %q", input, got)
		}
	}
}

func TestXGoSourceList(t *testing.T) {
	dir := sourceTrees(t, []sourceFile{
		{"main.xgo", "echo twice(21)\n"},
		{"helper.gop", "func twice(n int) int {return 2*n}\n"},
		{"unused.xgo", "invalid(\n"},
	})[0]
	main, helper := filepath.Join(dir, "main.xgo"), filepath.Join(dir, "helper.gop")
	var out bytes.Buffer
	if err := runTo([]string{helper, main}, &out); err != nil || out.String() != "42\n" {
		t.Fatalf("output %q, err %v", out.String(), err)
	}
	for _, names := range [][]string{{main, helper, main}, {main, helper, "extra.go"}} {
		if err := runTo(names, &out); err == nil {
			t.Errorf("accepted %v", names)
		}
	}
}

func TestRunArguments(t *testing.T) {
	dir := t.TempDir()
	src, image := filepath.Join(dir, "main.go"), filepath.Join(dir, "app.ixb")
	if err := os.WriteFile(src, []byte(`package main
 import "os"
 var first=os.Args[0]
 func Args()string{return first+"|"+os.Args[1]+"|"+os.Args[2]+"|"+os.Args[3]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"build", "-o", image, src}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{src, image} {
		var out bytes.Buffer
		err := runTo([]string{"run", "-func", "Args", name, "--", "-budget", "two words", "--"}, &out)
		if err != nil || out.String() != name+"|-budget|two words|--\n" {
			t.Fatal(out.String(), err)
		}
	}
}

func TestExitStatus(t *testing.T) {
	dir := t.TempDir()
	src, image := filepath.Join(dir, "exit.go"), filepath.Join(dir, "exit.ixb")
	if err := os.WriteFile(src, []byte(`package main
 import "os"
 func init(){if len(os.Args)>1 {os.Exit(7)}}
 func main(){ os.Exit(0) }`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"build", "-o", image, src}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{src, image} {
		for _, tc := range []struct {
			args []string
			want int
		}{{[]string{path}, 0}, {[]string{path, "--", "init"}, 7}} {
			var out, diag bytes.Buffer
			err := execute(tc.args, os.Stdin, &out, &diag)
			if got := cli.Status(err, &diag); got != tc.want || out.Len() != 0 || diag.Len() != 0 {
				t.Fatalf("%v: %d %s %s", tc.args, got, &out, &diag)
			}
		}
	}
}

func TestRunStandardStreams(t *testing.T) {
	dir := t.TempDir()
	src, image := filepath.Join(dir, "main.go"), filepath.Join(dir, "main.ixb")
	if err := os.WriteFile(src, []byte(`package main
	import ("os";"fmt";"io")
	func init(){fmt.Fprintln(os.Stderr,"ready")}
	func main(){io.Copy(os.Stdout,os.Stdin);fmt.Println("done")}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if err := execute([]string{"build", "-o", image, src}, nil, &out, &diag); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{src, image} {
		if err := execute([]string{path}, strings.NewReader("abc/"), &out, &diag); err != nil {
			t.Fatal(err)
		}
		if out.String() != "abc/done\n" || diag.String() != "ready\n" {
			t.Fatalf("%s: stdout %q, stderr %q", path, out.String(), diag.String())
		}
		out.Reset()
		diag.Reset()
	}
}
