package upstream

import (
	"fmt"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/transform"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Run creates and closes Ch before exercising any of the receive helpers.
const closedChannelTest = "TestInstructionUnaryReceiveWithoutSSASourceTable"

func (p probe) needsClosedChannel(f *replayFixture) bool {
	return f.test == closedChannelTest && p.name != "Run"
}

func setupFailure(result any, err error) outcome {
	return outcome{Stage: "fixture", Failure: fmt.Sprintf("Run()=%v, %v, expected true", result, err)}
}

func TestUninitializedReceive(t *testing.T) {
	src := scriptsFor(scanCorpus(t), "instruction_test.go", closedChannelTest, "main")
	if len(src) != 1 {
		t.Fatalf("got %d receive fixtures", len(src))
	}
	p, err := compiler.Compile("main.go", src[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"GlobalSingle", "GlobalCommaOK"} {
		f, err := i.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := invoke(f, 1); err != ixgo2.ErrWouldBlock {
			t.Fatalf("%s before Run: %v", name, err)
		}
	}
}

// Follow transform_test.runSrc on the reference side. Loading a normal
// interpreter directly can fail earlier, before the transformation runs.
func (p probe) transformReference(ctx *ixgo.Context, src string, fixture *replayFixture) outcome {
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		return outcome{Stage: "compile", Failure: err.Error()}
	}
	if err := transform.Transform(pkg); err != nil {
		return outcome{Stage: "transform", Failure: err.Error()}
	}
	return p.inputs(fixture, func([]ixgo2.Value) (any, error) {
		_, err := ctx.RunPkg(pkg, "main.go", nil)
		return nil, err
	})
}
