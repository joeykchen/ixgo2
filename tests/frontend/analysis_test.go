package frontend_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImportedGenericAnalysis(t *testing.T) {
	// Only the package declaring the generic function imports unsafe.
	// Emitting its specialization queues a recursive helper in another package.
	b := x.Bindings{
		"steps": x.SourcePackage{"step.go": `package steps
func Count[T ~int](n T) int {
	if n==0 { return 0 }
	return 1+Count(n-1)
}`},
		"views": x.SourcePackage{"view.go": `package views
import ("steps";"unsafe")
func Bump[T ~int](n T) int {
	if n < 0 {panic("negative")}
	a := []int{steps.Count(n)}
	p := unsafe.SliceData(a)
	*p += 2
	return a[0]
}`},
	}
	const src = `import "views"
type Number int
var V=views.Bump(Number(19))
func Run() int { return V+views.Bump(19) }
func Fail() { views.Bump(-1) }`
	var first []byte
	for range 2 {
		p := ixgotest.Compile(t, src, b)
		image := ixgotest.Marshal(t, p)
		if first != nil && !bytes.Equal(first, image) {
			t.Fatal("unstable generic image")
		}
		first = image
		loaded, err := x.LoadBytecode(image)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []*x.Program{p, loaded} {
			i := ixgotest.New(t, q)
			if got := ixgotest.Invoke(t, i, "Run").Int(); got != 42 {
				t.Fatal(got)
			}
			_, err := ixgotest.Bind(t, i, "Fail").Call()
			var fault *x.PanicError
			if !errors.As(err, &fault) || fault.Position.Filename != "views/view.go" || fault.Position.Line != 4 {
				t.Fatalf("lost generic declaration position: %v", err)
			}
		}
	}
}

func TestImportedTemplateKeepsDeclarationTypes(t *testing.T) {
	// Reusing the declaration package's types.Info too early makes T(127)+1
	// a constant overflow when Wrap is specialized for int8.
	hosts := x.Bindings{
		"wrap": x.SourcePackage{"wrap.go": `package wrap
func Wrap[T ~int8]() T { return T(127) + 1 }`},
		"stage": x.SourcePackage{"stage.go": `package stage
import "wrap"
var N = int(wrap.Wrap[int8]())`},
	}
	p := ixgotest.Compile(t, `import "stage"
var N = stage.N
func run() int {return N}`, hosts)
	ixgotest.CheckRoundTrip(t, p, -128)
}

func TestReplExpressionAnalysis(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval(`import "unsafe"`); err != nil {
		t.Fatal(err)
	}
	for _, expr := range []string{
		`func() int {a := []int{42}; return *unsafe.SliceData(a)}()`,
		`func() int {n:=41; f:=func(){n++}; f(); return n}()`,
	} {
		if _, got, err := r.Eval(expr); err != nil || fmt.Sprint(got) != "[42 int]" {
			t.Fatal(expr, got, err)
		}
	}
}

func BenchmarkCompileImportChain(b *testing.B) {
	for _, size := range []int{128, 1024} {
		sources := x.Bindings{"p0": x.SourcePackage{"p.go": "package p0;const N=1"}}
		for i := 1; i < size; i++ {
			sources[fmt.Sprint("p", i)] = x.SourcePackage{"p.go": fmt.Sprintf("package p%d;import \"p%d\";const N=p%d.N+1", i, i-1, i-1)}
		}
		src := fmt.Sprintf("package main;import \"p%d\";func Run()int{return p%d.N}", size-1, size-1)
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := compiler.Compile("main.go", src, sources); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
