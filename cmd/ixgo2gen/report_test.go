//go:build !js && !wasip1

package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestReportSkipped(t *testing.T) {
	t.Setenv("GOFILE", "")
	t.Setenv("IXGO2GEN_CHECK", "")
	t.Chdir(testModule(t, map[string]string{
		"go.mod":  "module example.org/demo\n\ngo 1.26.0\n",
		"gox.mod": "xgo 1.8.0\n\nproject main.plan Plan example.org/demo/library\nclass -embed *.task TaskBase\n",
		"library/lib.go": `package library
const XGoPackage = true
type Plan struct{}
type TaskBase struct{}
type Task interface { Main(); Assign(int) }
func (*Plan) Add(int) {}
func (*Plan) Query() map[string]map[string]int { return nil }
func (*TaskBase) Assign(int) {}
func XGot_Plan_Main(p interface{ MainEntry() }, tasks ...Task) { p.MainEntry() }
func ReadSnapshot() map[string]map[string]int { return nil }
func Present() int { return 42 }
func Listen(*Plan, any, any) {}
func XGot_Plan_XGox_Listen[T any](p *Plan, h func(T)) { var v T; Listen(p, v, h) }
//ixgo:exclude
func Hidden() map[string]map[string]int { return nil }
const Imaginary = 1i
`,
	}))
	for _, args := range [][]string{
		{"host", "-o", "host", "-classpkg", "classes"},
		{"ext", "-o", "ext/ext.go", "-pkg", "ext"},
	} {
		t.Run(args[0], func(t *testing.T) {
			generate := func(extra ...string) string {
				t.Helper()
				var buf bytes.Buffer
				flags := flag.NewFlagSet("ixgo2gen", flag.ContinueOnError)
				flags.SetOutput(&buf)
				if args[0] == "ext" {
					extra = append(extra, "example.org/demo/library")
				}
				if err := run(flags, append(args, extra...)); err != nil {
					t.Fatal(err)
				}
				return buf.String()
			}
			if got := generate(); got != "" {
				t.Fatalf("unexpected default diagnostics: %s", got)
			}
			got := generate("-report-skipped", "-check")
			if repeat := generate("-report-skipped"); repeat != got {
				t.Errorf("inconsistent reports: check %q, generation %q", got, repeat)
			}
			for _, want := range []string{
				"skip example.org/demo/library.Imaginary (lib.go:16): unsupported",
				"skip example.org/demo/library.Plan.Query (lib.go:7): unsupported result 1 of type map[string]map[string]int",
				"skip example.org/demo/library.ReadSnapshot (lib.go:10): unsupported result 1 of type map[string]map[string]int",
			} {
				if strings.Count(got, want) != 1 {
					t.Errorf("want one %q in %q", want, got)
				}
			}
			if args[0] == "ext" && strings.Contains(got, "XGot_Plan_XGox_Listen") {
				t.Errorf("reported a generated callback bridge: %s", got)
			}
			if strings.Contains(got, "Hidden") || strings.Contains(got, "Present") {
				t.Errorf("reported excluded or compatible export: %s", got)
			}
		})
	}
	err := generatorCommand("ext", "-report-skipped", "example.org/demo/library")("ReadSnapshot")
	if err == nil || !strings.Contains(err.Error(), "ReadSnapshot: unsupported result 1") {
		t.Fatalf("explicit selection must fail, got %v", err)
	}
}
