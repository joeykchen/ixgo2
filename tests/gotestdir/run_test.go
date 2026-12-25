//go:build ixgo2_gotestdir

// Run the pinned Go test directory cases through both ixgo2 entry paths.
package gotestdir_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ix "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

const basic = `
alias1.go append.go bigmap.go chancap.go char_lit.go clear.go closedchan.go
closure1.go closure2.go closure4.go closure7.go complit.go compos.go const.go
const3.go const4.go convT2X.go convert.go convert4.go ddd.go decl.go defer.go
defernil.go deferprint.go divide.go float_lit.go for.go func.go goprint.go
helloworld.go if.go initcomma.go initialize.go inline_literal.go intcvt.go
iota.go makeslice.go mapclear.go method.go method3.go method5.go method7.go
named.go range.go range3.go range4.go recover.go recover1.go rename.go
reorder.go reorder2.go shift3.go simassign.go switch.go typeswitch.go
typeswitch1.go varinit.go zerodivide.go zerosize.go
abi/convT64_criteria.go
chan/fifo.go chan/powser1.go chan/powser2.go chan/select.go chan/select7.go
chan/sendstmt.go
fixedbugs/bug303.go fixedbugs/bug328.go fixedbugs/bug370.go
fixedbugs/bug512.go fixedbugs/issue14646.go fixedbugs/issue16130.go
fixedbugs/issue16870.go fixedbugs/issue16948.go fixedbugs/issue16985.go
fixedbugs/issue18149.go fixedbugs/issue19040.go fixedbugs/issue22662.go
fixedbugs/issue24449.go fixedbugs/issue25897b.go fixedbugs/issue29504.go
fixedbugs/issue31419.go fixedbugs/issue32187.go fixedbugs/issue4085b.go
fixedbugs/issue43942.go fixedbugs/issue48536.go fixedbugs/issue59411.go
fixedbugs/issue60601.go fixedbugs/issue65417.go fixedbugs/issue65962.go
fixedbugs/issue71857.go
interface/convert.go interface/convert1.go interface/convert2.go
interface/embed.go interface/noeq.go interface/receiver.go
ken/chan.go ken/chan1.go ken/cplx3.go ken/embed.go ken/shift.go
typeparam/append.go typeparam/double.go typeparam/index.go
typeparam/issue42758.go typeparam/issue45722.go typeparam/issue47713.go
typeparam/issue50002.go typeparam/issue51700.go typeparam/issue52228.go
typeparam/mdempsky/16.go typeparam/typeswitch1.go typeparam/typeswitch2.go
typeparam/typeswitch3.go typeparam/typeswitch4.go
`
const extra = `
map.go recover2.go recover3.go stringrange.go utf.go
fixedbugs/issue54220.go fixedbugs/issue57184.go
typeparam/boundmethod.go typeparam/list2.go typeparam/map.go
typeparam/slices.go typeparam/stringer.go
`

func TestRun(t *testing.T) {
	dir := os.Getenv("IXGO2_GO_TEST")
	if dir == "" {
		dir = filepath.Join(runtime.GOROOT(), "test")
	}
	h := sha256.New()
	seen := map[string]bool{}
	for _, group := range []struct{ label, files string }{{"core", basic}, {"std", extra}} {
		for _, name := range strings.Fields(group.files) {
			if seen[name] {
				t.Fatalf("duplicate test %s", name)
			}
			seen[name] = true
			src, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join(dir, strings.TrimSuffix(name, ".go")+".out"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			fmt.Fprintf(h, "%s\x00%s\x00%s\x00", name, src, want)
			t.Run(group.label+"/"+name, func(t *testing.T) {
				var out bytes.Buffer
				bindings := ix.PrintBindings(&out)
				if group.label == "std" {
					maps.Copy(bindings, common.Bindings())
					maps.Copy(bindings, extended.Bindings())
					maps.Copy(bindings, jsonv1.Bindings())
				}
				p, err := compiler.Compile(name, string(src), bindings)
				if err != nil {
					t.Fatal(err)
				}
				t.Run("source", func(t *testing.T) { run(t, p, &out, want) })
				t.Run("image", func(t *testing.T) { run(t, ixgotest.Rebind(t, p, bindings), &out, want) })
			})
		}
	}
	// A missing .out normally means empty output. Check the whole corpus
	// as well, so a missing golden file or a changed recipe cannot go unnoticed.
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "b5558aeadf001e13b6f4aae2238341f04e9f11ed41df83f232b5de5133a216f0" {
		t.Fatalf("Go test inputs changed (%d files, sha256 %s), verify against go1.26.5", len(seen), got)
	}
}

func run(t *testing.T, p *ix.Program, out *bytes.Buffer, want []byte) {
	t.Helper()
	out.Reset()
	const budget = 100_000_000
	instance, err := p.NewWithConfig(ix.InstanceConfig{InitBudget: budget})
	if err != nil {
		t.Fatal(err)
	}
	main := ixgotest.Bind(t, instance, "main")
	main.Budget = budget
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := main.CallContext(ctx); err != nil {
		main.Cancel()
		if exit, ok := errors.AsType[*ix.ExitError](err); !ok || exit.Code != 0 {
			t.Fatalf("%v\n%s", err, out.Bytes())
		}
	}
	if got := bytes.ReplaceAll(out.Bytes(), []byte("\r\n"), []byte("\n")); !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
