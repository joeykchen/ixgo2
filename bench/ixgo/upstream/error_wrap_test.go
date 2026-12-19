package upstream

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/strconv"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	qerrors "github.com/qiniu/x/errors"
)

const errorPackage = "github.com/qiniu/x/errors"

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Name: "errors", Path: errorPackage,
		NamedTypes: map[string]reflect.Type{"Frame": reflect.TypeFor[qerrors.Frame]()},
		Funcs:      map[string]reflect.Value{"NewFrame": reflect.ValueOf(qerrors.NewFrame)}})
}

// Keep the host's concrete *Frame inside the error interface used by XGo.
// The script declaration checks the argument types and preserves args...
func bindErrorWrap(hosts ixgo2.Bindings) {
	hosts["strconv.Atoi"] = strconv.Atoi
	hosts[errorPackage] = ixgo2.SourcePackage{"frame.go": `package errors
		import "bridge"
		func NewFrame(err error, code, file string, line int, fn string, args ...any)error{
			return bridge.Frame(err, code, file, line, fn, args)
		}
	`}
	hosts["bridge.Frame"] = func(a ...any) error {
		cause, _ := a[0].(error)
		return qerrors.NewFrame(cause, a[1].(string), a[2].(string), a[3].(int), a[4].(string), a[5].([]any)...)
	}
}

func TestReplayErrorWrap(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Path != "xgobuild/build_test.go" || s.Test != "TestErrorWrap" {
			continue
		}
		r := replay(s, report)
		if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Reference.Print == "" {
			t.Fatalf("%+v", r)
		}
		hosts := ixgo2.Bindings{}
		bindErrorWrap(hosts)
		p, err := compiler.Compile("main.go", s.Source, hosts)
		if err != nil {
			t.Fatal(err)
		}
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		add, err := i.Bind("add")
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ x, y, code string }{{"bad", "5", "strconv.Atoi(x)"}, {"5", "bad", "strconv.Atoi(y)"}} {
			v, err := invoke(add, 1, ixgo2.String(tc.x), ixgo2.String(tc.y))
			if err != nil {
				t.Fatal(err)
			}
			_, cause := strconv.Atoi("bad")
			want := qerrors.NewFrame(cause, tc.code, "main.xgo", 7, "main.add")
			if got := v.Results()[1].Interface(); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v want %#v", got, want)
			}
		}
		return
	}
	t.Fatal("missing original error wrapping script")
}
