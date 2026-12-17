package upstream

import (
	"regexp"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
)

var (
	callerLine = regexp.MustCompile(`^[1-9][0-9]* ([^ ]+) (.+) ([1-9][0-9]*)$`)
	frameLine  = regexp.MustCompile(`^\{[1-9][0-9]* 0x[1-9a-f][0-9a-f]* ([^ ]+) (.+) ([1-9][0-9]*) [0-9]+ [1-9][0-9]*(?: \{<nil> <nil>\})?\}$`)
)

// The two interpreters have different PC spaces and implementations of
// runtime. Compare all frame names in order and all script file/line pairs.
// The source itself independently asserts the expected stack after recover.
func stackOutput(test string, o *outcome) {
	var line *regexp.Regexp
	switch {
	case test == "TestRuntimeCaller":
		line = callerLine
	case strings.HasPrefix(test, "TestRuntimeCallers"):
		line = frameLine
	default:
		return
	}
	if o.Stage != "" {
		return
	}
	var buf strings.Builder
	for _, s := range strings.Split(strings.TrimSuffix(o.Print, "\n"), "\n") {
		m := line.FindStringSubmatch(s)
		if m == nil {
			o.Stage, o.Failure = "trace", "invalid runtime frame: "+s
			return
		}
		buf.WriteString(m[1])
		if m[1] != "runtime.Callers" && m[1] != "runtime.gopanic" {
			buf.WriteString(" " + m[2] + ":" + m[3])
		}
		buf.WriteByte('\n')
	}
	o.Print = buf.String()
}

func TestReplayRootCallers(t *testing.T) {
	report := scanCorpus(t)
	for _, src := range scriptsFor(report, "execution_test.go", "TestRootFrameCallersAndGC", "main") {
		const file = "root_callers.go"
		ctx := ixgo.NewContext(ixgo.ExperimentalSupportGC)
		i, err := ctx.LoadInterp(file, src)
		if err != nil {
			t.Fatal(err)
		}
		defer i.UnsafeRelease()
		if _, err = i.RunFunc("main"); err != nil {
			t.Fatal(err)
		}
		addr, ok := i.GetVarAddr("gotNames")
		if !ok {
			t.Fatal("no gotNames")
		}
		checkWork(t, *addr.(*[]string))
		_, inst := compileSymbols(t, file, src)
		addr, ok = inst.GlobalAddr("gotNames")
		if !ok {
			t.Fatal("missing live slice")
		}
		f, err := inst.Bind("main")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = invoke(f, 1); err != nil {
			t.Fatal(err)
		}
		names, ok := inst.Global("gotNames")
		if !ok {
			t.Fatal("no gotNames")
		}
		checkWork(t, names.Strings())
		checkWork(t, *addr.(*[]string))
	}
}

func checkWork(t *testing.T, names []string) {
	t.Helper()
	n := 0
	for _, s := range names {
		if s == "main.work" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one main.work frame, got %q", names)
	}
}
