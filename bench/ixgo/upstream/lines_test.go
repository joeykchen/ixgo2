package upstream

import (
	"bytes"
	"io"
	"iter"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/qiniu/x/osx"
)

const osxPath = "github.com/qiniu/x/osx"

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Name: "osx", Path: osxPath, Funcs: map[string]reflect.Value{"Lines": reflect.ValueOf(osx.Lines)}})
}

// Drive the real iterator. Each requested read and each yield runs as
// ordinary script code, preserving the VM's call stack and instruction budget.
type lineTask struct {
	next  func() (any, bool)
	stop  func()
	yield func(any) bool
	n     int
	err   error
}

func (s *lineTask) Read(p []byte) (int, error) {
	if !s.yield(p) {
		return 0, io.EOF
	}
	return s.n, s.err
}

func (s *lineTask) run(yield func(any) bool) {
	s.yield = yield
	for line := range osx.Lines(s) {
		if !yield(line) {
			return
		}
	}
}

// Cancel abandons script defers. A probe owns all outstanding pulls
// and must release them even on an interrupted read.
type lineTasks map[*lineTask]bool

func (tasks lineTasks) close(s *lineTask) {
	delete(tasks, s)
	s.stop()
}

func (tasks lineTasks) stopAll() {
	for s := range tasks {
		tasks.close(s)
	}
}

func nextLineEvent(request any) any {
	s, ok := request.(*lineTask)
	if !ok {
		reply := request.([]any)
		s = reply[0].(*lineTask)
		s.n = reply[1].(int)
		s.err, _ = reply[2].(error)
	}
	event, _ := s.next()
	return event
}

func bindLines(hosts ixgo2.Bindings) lineTasks {
	tasks := make(lineTasks)
	hosts["bridge.Open"] = func(any) any {
		s := new(lineTask)
		s.next, s.stop = iter.Pull(s.run)
		tasks[s] = true
		return s
	}
	hosts["bridge.Next"] = nextLineEvent
	hosts["bridge.Close"] = func(x any) any { tasks.close(x.(*lineTask)); return nil }
	hosts[osxPath] = ixgo2.SourcePackage{"lines.go": `package osx
		import("io";"bridge")
		func Lines(r io.Reader)func(func(string)bool){
			return func(yield func(string)bool){
				s:=bridge.Open(nil)
				defer bridge.Close(s)
				event:=bridge.Next(s)
				for event!=nil{
					if line,ok:=event.(string);ok{
						if !yield(line){return}
						event=bridge.Next(s)
					}else{
						n,err:=r.Read(event.([]byte))
						event=bridge.Next([]any{s,n,err})
					}
				}
			}
		}
	`}
	return tasks
}

func TestReplayIoxLines(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Path != "xgobuild/build_test.go" || s.Test != "TestIoxLines" {
			continue
		}
		// The generated script declares r without initializing it.
		if row := replay(s, report); row.Status != "panic_match" {
			t.Fatalf("nil reader: %+v", row)
		}
		checkLineInputs(t, s.Source)
		return
	}
	t.Fatal("missing original lines script")
}

func lineFixture(t *testing.T) (*replayFixture, ixgo2.Bindings) {
	out := new(bytes.Buffer)
	hosts := ixgo2.PrintBindings(out)
	f := &replayFixture{out: out, lines: bindLines(hosts)}
	t.Cleanup(f.lines.stopAll)
	return f, hosts
}

// The reference lets the host assign the reader directly. The candidate
// constructs it from the same input in a separate script file.
func checkLineInputs(t *testing.T, source string) {
	ref := loadReference(t, source)
	address, ok := ref.GetVarAddr("r")
	if !ok {
		t.Fatal("missing reader")
	}
	f, hosts := lineFixture(t)
	out := f.out
	p, err := compiler.CompileFiles(map[string]string{
		"main.go": source,
		"input.go": `package main
			import "strings"
			func feed(s string){r=strings.NewReader(s);main()}
		`,
	}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	f.pkg = p
	for _, text := range []string{"", "a\r\n\nz\rx", "你好\n世界", strings.Repeat("s", 4100) + "\ntail"} {
		referenceOutput.Reset()
		*address.(*io.Reader) = strings.NewReader(text)
		if _, err := ref.RunFunc("main"); err != nil {
			t.Fatal(err)
		}
		for _, budget := range []int{1, limit} {
			out.Reset()
			if err := f.reset(budget); err != nil {
				t.Fatal(err)
			}
			f.call("feed", ixgo2.String(text))
			if out.String() != referenceOutput.String() || len(f.lines) != 0 {
				t.Fatalf("input bytes=%d budget=%d active=%d, got %q want %q", len(text), budget, len(f.lines), out.String(), referenceOutput.String())
			}
		}
	}
}

func TestIoxLinesStop(t *testing.T) {
	f, hosts := lineFixture(t)
	out := f.out
	p, err := compiler.Compile("test.go", `package main
	import "github.com/qiniu/x/osx"
	type reader struct{ calls int }
	func (r *reader) Read(p []byte)(int,error){
		r.calls++
		if r.calls>1{panic("read after early stop")}
		return copy(p,"first\n"),nil
	}
	func early()int{
		r:=&reader{}
		for s:=range osx.Lines(r){
			if s!="first"{return -1}
			break
		}
		return r.calls
	}
	type blocked struct{}
	func (blocked) Read(p []byte)(int,error){var q chan int;return <-q,nil}
	func wait(){for range osx.Lines(blocked{}){}}
	`, hosts)
	if err != nil {
		t.Fatal(err)
	}
	f.pkg = p
	for _, budget := range []int{1, limit} {
		if err := f.reset(budget); err != nil {
			t.Fatal(err)
		}
		if n := f.call("early").Int(); n != 1 || len(f.lines) != 0 {
			t.Fatalf("reads %d, active %d", n, len(f.lines))
		}
		wait := probe{name: "wait"}
		if o := wait.candidate(p, out, budget, f); o.Stage != "blocked" || len(f.lines) != 0 {
			t.Fatalf("after cancel: %+v active=%d", o, len(f.lines))
		}
	}
}
