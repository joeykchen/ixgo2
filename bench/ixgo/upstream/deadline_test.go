package upstream

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/context"
	"github.com/joeykchen/ixgo2/compiler"
)

// The script's 1 ms deadline should fire before its 10 s timer in all
// twenty instances. A separate host deadline bounds broken implementations.
func TestConcurrentScriptDeadlines(t *testing.T) {
	scripts := scriptsFor(scanCorpus(t), "race_test.go", "TestContextCancelRace", "main")
	if len(scripts) != 1 {
		t.Fatalf("found %d deadline scripts", len(scripts))
	}
	src := scripts[0]
	p, err := compiler.Compile("ctx.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for j := range 20 {
		group.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			ref := ixgo.NewContext(ixgo.SupportMultipleInterp)
			ref.RunContext = ctx
			if code, err := ref.RunFile("ctx.go", src, nil); err != nil || code != 0 {
				t.Errorf("ixgo %d: exit=%d err=%v", j, code, err)
				return
			}
			i, err := p.New()
			if err != nil {
				t.Error(err)
				return
			}
			f, err := i.Bind("main")
			if err != nil {
				t.Error(err)
				return
			}
			budget := []int{1, limit}[j%2]
			if _, err = invokeContext(ctx, f, budget); err != nil {
				t.Errorf("ixgo2 %d: %v", j, err)
			}
		})
	}
	group.Wait()
}
