package upstream

import (
	"fmt"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type linkPoint struct{ x, y int }
type pointCalls []string

func (c *pointCalls) add(nums ...int) (sum int) {
	*c = append(*c, fmt.Sprint("add", nums))
	for _, v := range nums {
		sum += v
	}
	return
}
func (c *pointCalls) newPoint(x, y int) *linkPoint {
	*c = append(*c, fmt.Sprintf("new %d %d", x, y))
	return &linkPoint{x, y}
}
func (c *pointCalls) scale(pt linkPoint, n int) linkPoint {
	*c = append(*c, fmt.Sprintf("scale %v %d", pt, n))
	return linkPoint{pt.x * n, pt.y * n}
}
func (c *pointCalls) setScale(pt *linkPoint, n int) {
	*c = append(*c, fmt.Sprintf("set %v %d", *pt, n))
	pt.x *= n
	pt.y *= n
}

func pointArg(c ixgo2.FunctionCall) linkPoint {
	return linkPoint{c.Field(0, 0).Int(), c.Field(0, 1).Int()}
}
func (p linkPoint) record() ixgo2.Value { return ixgo2.Record(ixgo2.Int(p.x), ixgo2.Int(p.y)) }

// The two upstream tests have the exact same main source. Select their
// package sources independently and observe which calls actually reached
// the registered hosts, even when a source implementation would also pass.
func TestReplayExternalLinkFunctions(t *testing.T) {
	report := scanCorpus(t)
	source := func(test, pkg string) string {
		t.Helper()
		src := scriptsFor(report, "interp_test.go", "TestLinkname"+test, pkg)
		if len(src) != 1 {
			t.Fatalf("%s %s sources: %d", test, pkg, len(src))
		}
		return src[0]
	}
	main := source("Extern", "main")
	if main != source("Source", "main") {
		t.Fatal("source and external fixtures diverged")
	}
	small, full := source("Extern", "pkg"), source("Source", "pkg")
	const (
		addHost = 1 << iota
		newHost
		scaleHost
		setHost
		all = addHost | newHost | scaleHost | setHost
	)
	cases := []struct {
		name, pkg string
		register  int
		wantErr   string
	}{
		{"Source", full, 0, ""},
		{"Extern", small, all &^ addHost, ""},
		{"Override", full, all, ""},
		{"OverrideAdd", full, addHost, ""},
		{"OverrideNew", full, newHost, ""},
		{"OverrideScale", full, scaleHost, ""},
		{"OverrideSet", full, setHost, ""},
		{"HostOnly", "package pkg", all, ""},
		{"MissingNew", small, all &^ newHost, "main.go:17:6: main.newPoint missing function body"},
		{"MissingScale", small, all &^ scaleHost, "main.go:20:6: main.scalePoint missing function body"},
		{"MissingSet", small, all &^ setHost, "main.go:23:6: main.setScale missing function body"},
		{"MissingAdd", "package pkg", all &^ addHost, "main.go:9:6: main.add missing function body"},
		{"MissingPackage", "", all, "main.go:4:4: could not import pkg (not found package)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ixgo.NewContext(0)
			bindings := ixgo2.Bindings{}
			if tc.pkg != "" {
				if err := ctx.AddImportFile("pkg", "pkg.go", tc.pkg); err != nil {
					t.Fatal(err)
				}
				bindings["pkg"] = ixgo2.SourcePackage{"pkg.go": tc.pkg}
			}
			var ref, got, expected pointCalls
			for j, b := range []struct {
				name, want string
				host       any
				direct     ixgo2.DirectFunc
			}{
				{"pkg.add", "add[100 200 300]", ref.add, func(c ixgo2.FunctionCall) ixgo2.Value { return ixgo2.Int(got.add(c.Arg(0).Ints()...)) }},
				{"pkg.New", "new 100 200", ref.newPoint, func(c ixgo2.FunctionCall) ixgo2.Value { return got.newPoint(c.Arg(0).Int(), c.Arg(1).Int()).record() }},
				{"pkg.point.scale", "scale {100 200} 2", ref.scale, func(c ixgo2.FunctionCall) ixgo2.Value { return got.scale(pointArg(c), c.Arg(1).Int()).record() }},
				{"pkg.(*point).setScale", "set {100 200} 3", ref.setScale, func(c ixgo2.FunctionCall) ixgo2.Value {
					p := pointArg(c)
					got.setScale(&p, c.Arg(1).Int())
					c.SetField(0, 0, ixgo2.Int(p.x))
					c.SetField(0, 1, ixgo2.Int(p.y))
					return ixgo2.Value{}
				}},
			} {
				if tc.register&(1<<j) != 0 {
					ctx.RegisterExternal(b.name, b.host)
					bindings[b.name] = ixgo2.LinkBinding{Target: b.direct}
					expected = append(expected, b.want)
				}
			}
			status, refErr := ctx.RunFile("main.go", main, nil)
			p, err := compiler.Compile("main.go", main, bindings)
			if tc.wantErr != "" {
				if status != 2 || err == nil || refErr == nil || refErr.Error() != tc.wantErr || err.Error() != tc.wantErr || len(ref) != 0 || len(got) != 0 {
					t.Fatalf("exit=%d ixgo=%v ixgo2=%v calls=%v/%v", status, refErr, err, ref, got)
				}
				return
			}
			if status != 0 || refErr != nil || err != nil || !slices.Equal(ref, expected) {
				t.Fatalf("exit=%d ixgo=%v ixgo2=%v calls=%v want=%v", status, refErr, err, ref, expected)
			}
			for _, budget := range []int{limit, 1} {
				got = nil
				i, err := p.New()
				if err != nil {
					t.Fatal(err)
				}
				f, err := i.Bind("main")
				if err != nil {
					t.Fatal(err)
				}
				if _, err = invoke(f, budget); err != nil || !slices.Equal(got, ref) {
					t.Fatalf("budget=%d err=%v got=%v want=%v", budget, err, got, ref)
				}
			}
		})
	}
}
