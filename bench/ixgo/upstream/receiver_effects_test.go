package upstream

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Static fixtures have no entry point. The same second file drives both VMs,
// checking visible effects rather than the reference's internal cache layout.
func TestReplayReceiverEffects(t *testing.T) {
	const file = "memo/check_test.go"
	report := scanCorpus(t)
	source := func(file, test, pkg string) string {
		t.Helper()
		in := scriptsFor(report, file, test, pkg)
		if len(in) != 1 {
			t.Fatalf("%s: got %d scripts", test, len(in))
		}
		return in[0]
	}
	for _, tc := range []struct{ name, pkg, body string }{
		{"TestReceiverHelperCache", "main", `func Run(n int)(int,int,int){p:=&S{V:2,W:7};r:=p.Wrap(n);return r,p.V,p.W}`},
		{"TestReceiverCacheCanonicalPointer", "main", `func Run(n int)(int,int,int){p:=&S{V:2};return p.One(n),p.Two(n),p.V}`},
		{"buildReceiverPackage", "cache", `func Run(n int)int{p:=&S{V:2};p.Rec(n);return p.V}`},
		{"TestReceiverAnalysisSafetyEdges", "main", `func Run(n int) (int,int,int,int,bool,string,float64,bool) {
    p, q := &S{V:2, Text:"abc"}, 3
    c := make(chan int,1)
    c <- n+1
    p.Loop(n)
    p.LocalBad(n)
    p.RemoteIndex(n%2)
    p.ReadGlobal(n)
    p.ChannelParameter(c)
    p.WriteInput(n,&q)
    p.ReadInput(n,&q)
    p.FieldPointer(n)
    p.BoolStore(n)
    return p.V, q, p.Phi(n), p.StringField(n), p.BoolResult(n), p.StringResult(n), p.Convert(n), p.Escape(n)==p
}`},
		{"TestReceiverDebugTransformAnalysis", "main", `func Run(n int) (int,int,int,int,int,int,float64) {
    p := &S{V:2}
    p.Add(n); a := p.V
    p.Neg(n); b := p.V
    p.Invert(n); c := p.V
    p.Double(n); d := p.V
    p.Assign(n); e := p.V
    p.Reverse(n+2)
    return a,b,c,d,e,p.V,p.Float(n)
}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runReceiverEffects(t, tc.pkg, map[string]string{
				"main.go":  source(file, tc.name, tc.pkg),
				"probe.go": "package " + tc.pkg + "\n" + tc.body,
			})
		})
	}
	const generic = "TestReceiverGenericAliasExecution"
	src := source(file, generic, "main")
	if src != source("memo/memo_test.go", "TestReceiverHelperTransforms", "main") {
		t.Fatal("receiver inputs diverged")
	}
	variants := receiverVariants(t, fixtureBlock(t, file, generic), src)
	for _, name := range []string{"ordinary", "generic", "alias"} {
		t.Run(name, func(t *testing.T) {
			code := variants[name]
			if code == "" || name != "ordinary" && code == src {
				t.Fatal("missing variant")
			}
			runReceiverEffects(t, "main", map[string]string{"main.go": code})
		})
	}
}

// Apply the original test's substitutions so the generated method sets track upstream.
func receiverVariants(t *testing.T, block *ast.BlockStmt, src string) map[string]string {
	t.Helper()
	variants := map[string]string{"ordinary": src}
	for node := range ast.Preorder(block) {
		cond, ok := node.(*ast.IfStmt)
		if !ok {
			continue
		}
		test, ok := cond.Cond.(*ast.BinaryExpr)
		if !ok {
			continue
		}
		id, ok := test.X.(*ast.Ident)
		if !ok || id.Name != "variant" {
			continue
		}
		code := src
		for _, stmt := range cond.Body.List {
			call := stmt.(*ast.AssignStmt).Rhs[0].(*ast.CallExpr)
			if call.Fun.(*ast.SelectorExpr).Sel.Name != "ReplaceAll" {
				t.Fatal("unexpected variant substitution")
			}
			code = strings.ReplaceAll(code, fixtureString(t, call.Args[1]), fixtureString(t, call.Args[2]))
		}
		variants[fixtureString(t, test.Y)] = code
	}
	return variants
}

func receiverReference(t *testing.T, pkg string, files map[string]string) *ixgo.Interp {
	t.Helper()
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.DisableMemo)
	ref, e := loadReferenceFiles(ctx, pkg, files)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(ref.UnsafeRelease)
	if e = ref.RunInit(); e != nil {
		t.Fatal(e)
	}
	return ref
}

func runReceiverEffects(t *testing.T, pkg string, files map[string]string) {
	t.Helper()
	ref := receiverReference(t, pkg, files)
	for _, on := range []bool{false, true} {
		prog, e := (compiler.Options{Memoize: on}).CompileFiles(files, nil)
		if e != nil {
			t.Fatal(e)
		}
		i, e := prog.New()
		if e != nil {
			t.Fatal(e)
		}
		for _, budget := range []int{limit, 1} {
			pair := instructionPair{t, ref, i, budget}
			for repeat := range 3 {
				for _, n := range []int{0, 1, 5} {
					v := pair.call("Run", x.Int(n))
					count := len(v.Results())
					got := typedValue(v.Interface(), count)
					want := typedValue(pair.run("Run", n), count)
					if got != want {
						t.Fatalf("Run(%d) memo=%v budget=%d repeat=%d: got %s want %s", n, on, budget, repeat, got, want)
					}
				}
			}
		}
	}
}
