package upstream

import (
	"bytes"
	"testing"

	"github.com/goplus/ixgo"
)

type entryMethod func()

func (m entryMethod) MainEntry() { m() }

func invokeEntry(call func()) {
	if call == nil {
		runtimeEntry(nil)
		return
	}
	runtimeEntry(entryMethod(call))
}

func runtimeEntry(v any) {
	if e, ok := v.(interface{ MainEntry() }); ok {
		e.MainEntry()
	}
}

func TestReplayRuntimeReflect(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Path == "interp_test.go" && s.Test == "TestRuntimeRefelct" {
			ctx := ixgo.NewContext(ixgo.OptionLoadRutimeImethod)
			var out bytes.Buffer
			ctx.SetPrintOutput(&out)
			ctx.RegisterExternal("main.run", runtimeEntry)
			if _, err := ctx.RunFile("main.go", s.Source, nil); err != nil {
				t.Fatal(err)
			}
			t.Logf("original ixgo output %q", out.String())
			got := replay(s, report)
			if got.Status != "match" || len(got.Calls) != 1 || got.Calls[0].Name != "main" || out.Len() == 0 || got.Calls[0].Fast.Print != out.String() {
				t.Fatalf("%+v", got)
			}
			return
		}
	}
	t.Fatal("missing TestRuntimeRefelct")
}
