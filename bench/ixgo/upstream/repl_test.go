package upstream

import (
	"bytes"
	"fmt"
	"go/ast"
	"log"
	"reflect"
	"regexp"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

type replFixture struct {
	lines, results, direct []string
	source                 string
}

func readRepl(t *testing.T, test string) replFixture {
	t.Helper()
	return readReplFile(t, "repl_test.go", test)
}

// Read literal Eval calls outside loops separately. Only the first input
// table drives the loop. Later ranges may contain symbol names or checks.
func readReplFile(t *testing.T, file, test string) (f replFixture) {
	t.Helper()
	stringsOf := func(list *ast.CompositeLit) []string {
		lines := make([]string, len(list.Elts))
		for i, item := range list.Elts {
			lines[i] = fixtureString(t, item)
		}
		return lines
	}
	ast.Inspect(fixtureBlock(t, file, test), func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if list, ok := n.Rhs[0].(*ast.CompositeLit); ok && len(n.Lhs) == 1 {
				switch fmt.Sprint(n.Lhs[0]) {
				case "list":
					f.lines = stringsOf(list)
				case "result":
					f.results = stringsOf(list)
				}
			}
		case *ast.RangeStmt:
			if list, ok := n.X.(*ast.CompositeLit); ok && f.lines == nil {
				f.lines = stringsOf(list)
			}
			return false
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok {
				switch sel.Sel.Name {
				case "AddImportFile":
					f.source = fixtureString(t, n.Args[2])
				case "Eval":
					f.direct = append(f.direct, fixtureString(t, n.Args[0]))
				}
			}
		case *ast.KeyValueExpr:
			if fmt.Sprint(n.Key) == "Source" {
				f.source = fixtureString(t, n.Value)
			}
		}
		return true
	})
	if len(f.lines)+len(f.direct) == 0 || f.results != nil && len(f.results) != len(f.lines) {
		t.Fatal("invalid REPL fixture", test)
	}
	return
}

func replayRepl(t *testing.T, test string) {
	t.Helper()
	ref := ixgo.NewRepl(ixgo.NewContext(0))
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	r := compiler.NewRepl(x.Bindings{
		"fmt.Println": func(v ...any) (int, error) { return fmt.Fprintln(&output, v...) },
		"log.Println": x.Procedure{Signature: reflect.TypeOf(logger.Println), Invoke: logger.Println},
	})
	address := regexp.MustCompile("^0x[1-9a-f][0-9a-f]*\n$")
	fixture := readRepl(t, test)
	for j, line := range fixture.lines {
		referenceOutput.Reset()
		output.Reset()
		wantTok, want, err := ref.Eval(line)
		if err != nil {
			t.Fatal(line, err)
		}
		tok, v, e := r.Eval(line)
		if fixture.results != nil && fixture.results[j] != "-" && fmt.Sprint(v) != fixture.results[j] {
			t.Fatalf("Eval(%q) got %v, expected literal %s", line, v, fixture.results[j])
		}
		// select prints the channel address, which belongs to each instance.
		a, b := referenceOutput.String(), output.String()
		if a != b && !(test == "TestReplSelect" && address.MatchString(a) && address.MatchString(b)) {
			t.Fatalf("Eval(%q) printed %q want %q", line, b, a)
		}
		if e != nil || tok != wantTok || fmt.Sprint(v) != fmt.Sprint(want) {
			t.Fatalf("Eval(%q) got %v %v %v, want %v %v", line, tok, v, e, wantTok, want)
		}
	}
}

func TestReplayReplState(t *testing.T) {
	for _, test := range []string{"TestReplExpr", "TestReplClosure", "TestReplVar", "TestReplInit", "TestReplFunLit"} {
		t.Run(test, func(t *testing.T) { replayRepl(t, test) })
	}
}

func TestReplayReplTracking(t *testing.T) {
	r := compiler.NewRepl(nil)
	r.SetFileName("execution_repl.go")
	var events []x.ExecutionPosition
	tr := x.NewExecutionTracker(func(e x.ExecutionPosition) { events = append(events, e) })
	defer tr.Close()
	rows := 0
	ast.Inspect(fixtureBlock(t, "execution_test.go", "TestExecutionTrackerReplPreservesValues"), func(n ast.Node) bool {
		a, ok := n.(*ast.CompositeLit)
		if !ok || a.Type != nil || len(a.Elts) != 4 {
			return true
		}
		src, want := fixtureString(t, a.Elts[0]), fixtureString(t, a.Elts[1])
		active, disabled := a.Elts[2].(*ast.Ident).Name == "true", a.Elts[3].(*ast.Ident).Name == "true"
		r.Options.ExecutionTracker = tr
		if disabled {
			r.Options.ExecutionTracker = nil
		}
		old := len(events)
		_, values, e := r.Eval(src)
		if e != nil || fmt.Sprint(values) != want {
			t.Fatalf("Eval(%q) got %v %v want %s", src, values, e, want)
		}
		if disabled && len(events) != old || active && len(events) < old+2 || old < len(events) && !events[len(events)-1].Clear {
			t.Fatal(src, events[old:])
		}
		rows++
		return false
	})
	if rows != 11 {
		t.Fatalf("expected 11 evaluations, got %d", rows)
	}
	for j, e := range events {
		if j > 0 && e.Sequence <= events[j-1].Sequence || !e.Clear && e.Position.Filename != "execution_repl.go" {
			t.Fatal(e)
		}
	}
}

func TestReplayReplImports(t *testing.T) {
	for _, test := range []string{"TestReplImports", "TestReplBlankImportThenNamedImport", "TestReplImportPreservesMainGlobals", "TestReplRuntimeVersionThenLogPrintln", "TestReplFunc", "TestReplTok"} {
		t.Run(test, func(t *testing.T) { replayRepl(t, test) })
	}
}

func TestReplayReplFlow(t *testing.T) {
	for _, test := range []string{"TestReplFor", "TestReplIf", "TestReplSwitch", "TestReplSelect"} {
		t.Run(test, func(t *testing.T) { replayRepl(t, test) })
	}
}

func TestReplayReplResults(t *testing.T) {
	for _, test := range []string{"TestReplLiteral", "TestReplType"} {
		t.Run(test, func(t *testing.T) { replayRepl(t, test) })
	}
}

func TestReplayReplRecovery(t *testing.T) {
	lines := readRepl(t, "TestReplInvalidImportDoesNotPoisonState").direct
	if len(lines) != 3 {
		t.Fatalf("unexpected inputs %v", lines)
	}
	ref := ixgo.NewRepl(ixgo.NewContext(0))
	r := compiler.NewRepl(nil)
	for j, line := range lines {
		_, want, e := ref.Eval(line)
		_, got, err := r.Eval(line)
		if (e != nil) != (j == 0) || (e != nil) != (err != nil) || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatal(line, got, err, want, e)
		}
	}
}

func TestReplayReplPackageInit(t *testing.T) {
	const test = "TestReplImportRunsPackageInit"
	fixture := readRepl(t, test)
	source := fixture.source
	if source == "" {
		t.Fatal("missing imported package")
	}
	const path = "test/replinit"
	ctx := ixgo.NewContext(0)
	if e := ctx.AddImportFile(path, "init.go", source); e != nil {
		t.Fatal(e)
	}
	ref := ixgo.NewRepl(ctx)
	r := compiler.NewRepl(x.Bindings{path: x.SourcePackage{"init.go": source}})
	r.Options.ExposeMethods = true
	lines := fixture.lines
	if len(lines) != 2 {
		t.Fatal(lines)
	}
	for _, line := range lines {
		_, want, e := ref.Eval(line)
		_, got, err := r.Eval(line)
		if e != nil || err != nil || fmt.Sprint(want) != fmt.Sprint(got) {
			t.Fatal(line, want, e, got, err)
		}
	}
	addr, ok := r.Instance().GlobalAddr("replinit.Value")
	if !ok || *addr.(*int) != 42 {
		t.Fatal(addr)
	}
	if _, _, err := r.Eval("replinit.Value++"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Eval(`import "runtime"`); err != nil {
		t.Fatal(err)
	}
	current, ok := r.Instance().GlobalAddr(path + ".Value")
	if !ok || current != addr || *addr.(*int) != 43 {
		t.Fatal(addr, current)
	}
}

func TestReplayReplAPI(t *testing.T) {
	ref := ixgo.NewRepl(ixgo.NewContext(0))
	r := compiler.NewRepl(nil)
	ref.SetFileName("repl.go")
	r.SetFileName("repl.go")
	lines := readReplFile(t, "context_test.go", "TestReplAPI").direct
	if len(lines) != 1 {
		t.Fatalf("unexpected Eval calls %q", lines)
	}
	wantTok, want, e := ref.Eval(lines[0])
	tok, got, err := r.Eval(lines[0])
	if err != nil || e != nil || wantTok != tok || fmt.Sprint(want) != fmt.Sprint(got) {
		t.Fatal(want, got, e, err)
	}
	if ref.Interp() == nil || r.Instance() == nil || ref.Source() == "" || r.Source() == "" {
		t.Fatal("missing live interpreter or REPL source")
	}
}
