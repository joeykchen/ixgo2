package upstream

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/time"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// The host and the first script timer both expire after one second.
// Either can win, but the full ten-iteration loop must never complete.
func TestRunContextDeadline(t *testing.T) {
	report := scanCorpus(t)
	scripts := scriptsFor(report, "interp_test.go", "TestRunContext", "main")
	if len(scripts) != 1 {
		t.Fatalf("found %d context inputs", len(scripts))
	}
	src := scripts[0]
	for _, s := range report.Scripts {
		if s.Source == src {
			r := replay(s, report)
			if r.Status != "blocked" || len(r.Calls) != 1 || r.Calls[0].Fast.Print != "hello world\n" {
				t.Fatalf("nonblocking replay: %+v", r)
			}
		}
	}
	check := func(label string, start time.Time) {
		t.Helper()
		d := time.Since(start)
		if d < 950*time.Millisecond || d > 6*time.Second {
			t.Fatalf("%s elapsed=%s", label, d)
		}
	}
	ref := ixgo.NewContext(0)
	// Match the original exit-code assertion. RunFile may still have a
	// writer on timeout, so its private buffer must not be read or reused.
	ref.SetPrintOutput(new(bytes.Buffer))
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	ref.RunContext = ctx
	code, err := ref.RunFile("main.go", src, nil)
	cancel()
	if code != 2 {
		t.Fatalf("ixgo exit=%d error=%v", code, err)
	}
	check("ixgo", start)

	var output bytes.Buffer
	p, err := compiler.Compile("main.go", src, ixgo2.PrintBindings(&output))
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		output.Reset()
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err = invokeContext(ctx, f, budget)
		cancel()
		if err != context.DeadlineExceeded {
			t.Fatalf("budget=%d: %v", budget, err)
		}
		check("ixgo2", start)
		if s := output.String(); !strings.HasPrefix(s, "hello world\n") || strings.Contains(s, "exit") {
			t.Fatalf("budget=%d output=%q", budget, s)
		}
		if _, err = f.Resume(); err != ixgo2.ErrIdle {
			t.Fatalf("after deadline: %v", err)
		}
	}
}
