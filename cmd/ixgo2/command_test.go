package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ixgo2 "github.com/goplus/ixgo2/runtime"
)

func TestREPL(t *testing.T) {
	for _, tc := range []struct{ name, input, want, diagnostic string }{
		{"declarations", `import "fmt"
x := 40
func pair() (int, string) {
    // } ignored
    return x+2, "ok{"
}
x++
pair()
println(fmt.Sprint(x))
`, "43 ok{\n41\n", ""},
		{"last line", "a := 40\na+2", "42\n", ""},
		{"symbol", "x := 42\n:inspect x\n:reset\n:inspect x\n:q\n12\n", "var main.x\n", "unknown symbol x"},
		{"keep state", "x := 42\nx = undefined\nx\n", "42\n", "undefined"},
		{"resume", "x := 1\nfor {}\nx+1\n", "2\n", ixgo2.ErrBudget.Error()},
		{"raw string", "x := `a\n{`\nx\n", "a\n{\n", ""},
		{"multiline comment", "/* first\n}\n*/\n21*2\n", "42\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			err := execute([]string{"repl", "-budget", "100"}, strings.NewReader(tc.input), &out, &diag)
			if err != nil || out.String() != tc.want {
				t.Fatalf("stdout %q, want %q, error %v", out.String(), tc.want, err)
			}
			if (tc.diagnostic == "" && diag.Len() != 0) || !strings.Contains(diag.String(), tc.diagnostic) {
				t.Fatalf("diagnostics %q, want %q", diag.String(), tc.diagnostic)
			}
		})
	}
}

func TestCLICommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "42\n"},
		{[]string{"repl", "-e", "20+1"}, "21\n"},
		{[]string{"version"}, "ixgo2 "},
	} {
		var out bytes.Buffer
		if err := execute(tc.args, strings.NewReader("6*7\n"), &out, &out); err != nil || !strings.HasPrefix(out.String(), tc.want) {
			t.Fatalf("%v: %q %v", tc.args, out.String(), err)
		}
	}
	if err := run([]string{"repl", "-budget", "5", "-e", "for{}"}); !errors.Is(err, ixgo2.ErrBudget) {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"run"}, {"version", "extra"}, {"repl", "bad.go"}, {"repl", "-budget", "0"}, {"build"}, {"repl", "-e", "bad("}} {
		if err := run(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestBytecodeCommand(t *testing.T) {
	for _, tc := range []struct{ file, src, want string }{
		{"script.go", `package main
import "fmt"
func init(){fmt.Print("ready ")}
func main(){fmt.Println(42)}
`, "ready 42\n"},
		{"script.xgo", `echo "answer", 6*7`, "answer 42\n"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			dir := t.TempDir()
			src, bin := filepath.Join(dir, tc.file), filepath.Join(dir, "out.ixb")
			if err := os.WriteFile(src, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := runTo([]string{"build", "-o", src, src}, &out); err == nil {
				t.Fatal("build accepted source as output")
			}
			if err := runTo([]string{"build", "-o", bin, src}, &out); err != nil || out.Len() != 0 {
				t.Fatalf("build: %q %v", out.String(), err)
			}
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			if err := runTo([]string{"run", "-budget", "1", bin}, &out); !errors.Is(err, ixgo2.ErrBudget) {
				t.Fatalf("bytecode budget: %v", err)
			}
			out.Reset()
			for _, args := range [][]string{{bin}, {"run", bin}} {
				if err := runTo(args, &out); err != nil || out.String() != tc.want {
					t.Fatalf("%q: %q %v", args, out.String(), err)
				}
				out.Reset()
			}
			if err := os.WriteFile(bin, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{bin}, {"dump", bin}} {
				if err := runTo(args, &out); err == nil {
					t.Errorf("%q accepted invalid image", args)
				}
			}
		})
	}
}

func TestDumpCommand(t *testing.T) {
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "sample.go"), filepath.Join(dir, "sample.ixb")
	const program = "package main\nfunc tick(n int) int { return n-1 }\n" +
		"func main() { println(\"</script><img src=x>\", tick(3)); panic(\"must not run\") }"
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	runCLI := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runTo(args, &out); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		return out.String()
	}
	plan := filepath.Join(dir, "plan.json")
	runCLI("build", "-plan", plan, "-o", bin, src)
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	text := runCLI("dump", bin)
	for _, want := range []string{"IXG2 v", "2 functions", "Entry points", "-> println", "sample.go:2", "IAddImm", "imm -1", "</script><img src=x>"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	tick := runCLI("dump", "-func", "tic", bin)
	_, rest, ok := strings.Cut(tick, "\n\n#")
	if !ok || !strings.Contains(tick, "  tick  ") || strings.Contains(tick, "Panic") {
		t.Fatalf("wrong functions: %s", tick)
	}
	id, _, _ := strings.Cut(rest, " ")
	if !strings.Contains(text, "-> #"+id+" tick") || runCLI("dump", "-func", "#"+id, bin) != tick {
		t.Fatalf("cannot follow call to #%s in %s", id, text)
	}
	if path := runCLI("dump", "-html", bin); path != bin+".html\n" {
		t.Fatalf("report path %q", path)
	}
	page, err := os.ReadFile(bin + ".html")
	if err != nil {
		t.Fatal(err)
	}
	html := runCLI("dump", "-html", "-o", "-", bin)
	if string(page) != html || !strings.Contains(html, "IAddImm") || strings.Contains(html, "</script><img") || !strings.Contains(html, "\\u003c/script\\u003e") {
		t.Fatal("invalid or unescaped HTML report")
	}
	for _, args := range [][]string{{"dump"}, {"dump", bin, bin}, {"dump", "-func", "absent", bin}, {"dump", "-o", bin, bin}} {
		if err := runTo(args, new(bytes.Buffer)); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if got := runCLI("dump", "-plan", plan, "-func", "#"+id, bin); !strings.Contains(got, "Frame=word") || !strings.Contains(got, "Static plan for ixgo2") || strings.Contains(got, "Frame=slot") {
		t.Fatalf("wrong filtered plan: %s", got)
	}
	if got := runCLI("dump", "-plan", plan, "-func", "main", "-html", "-o", "-", bin); !strings.Contains(got, `"Frame":"slot"`) || strings.Contains(got, `"Frame":"word"`) {
		t.Fatal("missing or incorrectly filtered HTML plan")
	}
	if err := runTo([]string{"dump", "-plan", plan, "-o", plan, bin}, new(bytes.Buffer)); err == nil {
		t.Fatal("overwrote plan")
	}
	data, err := os.ReadFile(plan)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot ixgo2.PlanSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, alter := range []func(*ixgo2.PlanSnapshot){
		func(p *ixgo2.PlanSnapshot) { p.ImageID = "different" },
		func(p *ixgo2.PlanSnapshot) { p.Functions = p.Functions[:1] },
		func(p *ixgo2.PlanSnapshot) { p.Functions[0].Name = "other" },
	} {
		bad := snapshot
		alter(&bad)
		raw, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plan, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := runTo([]string{"dump", "-plan", plan, bin}, new(bytes.Buffer)); err == nil {
			t.Fatal("accepted mismatched plan")
		}
	}
	if runCLI("dump", bin) != text {
		t.Fatal("dump changed the original image")
	}
}

func TestBuildOutputConflicts(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	const program = "package main\nfunc main() {}"
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "main.ixb")
	for _, args := range [][]string{
		{"-plan", src, dir},
		{"-plan", src, src},
		{"-plan", out, dir},
	} {
		if err := runTo(append([]string{"build", "-o", out}, args...), new(bytes.Buffer)); err == nil {
			t.Fatalf("accepted conflicting paths %v", args)
		}
	}
	if data, err := os.ReadFile(src); err != nil || string(data) != program {
		t.Fatal("overwrote source", err)
	}
}
