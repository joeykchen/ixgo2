package upstream

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayAppendLengthOverflow(t *testing.T) {
	sources := scriptsFor(scanCorpus(t), "execution_test.go", "TestAppendLengthOverflowDiagnostic", "main")
	if len(sources) != 1 {
		t.Fatalf("got %d scripts", len(sources))
	}
	const file = "append_overflow.go"
	items := make([]struct{}, math.MaxInt)
	ctx := ixgo.NewContext(ixgo.DisableMemo | ixgo.EnableBytecodeDispatch)
	var message string
	ctx.SetPanic(func(info *ixgo.PanicInfo) {
		if _, ok := info.Error.(ixgo.RuntimeError); !ok {
			return
		}
		pos := info.Position()
		if info.FunctionName() != "main.Run" || pos.IsValid() && (pos.Filename != file || pos.Line != 3) {
			t.Errorf("ixgo source %s at %v", info.FunctionName(), pos)
		}
		message = info.Error.Error()
	})
	ref, err := ctx.LoadInterp(file, sources[0])
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	if _, err := ref.RunFunc("Run", items); err == nil || message != "runtime error: len out of range" {
		t.Fatalf("ixgo err=%v panic=%q", err, message)
	}
	p, err := compiler.Compile(file, sources[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		_, err = instructionCall(t, i, budget, "Run", ixgo2.EmptyStructs(items))
		var e *ixgo2.PanicError
		if !errors.As(err, &e) || e.Function != "Run" || e.Position.Filename != file || e.Position.Line != 3 || fmt.Sprint(e.Value) != message {
			t.Fatalf("ixgo2 budget %d err=%v want %s at %s:3", budget, err, message, file)
		}
	}
}
