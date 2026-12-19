package upstream

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Pull suspends script frames, not host goroutines. Omit only the host
// scheduler probes from TestPull and TestPull2, keeping the value,
// exhaustion and stop assertions in their original loops.
func goroutineProbe(stmt ast.Stmt) bool {
	var target ast.Expr
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		target = s.Lhs[0]
	case *ast.ExprStmt:
		if c, ok := s.X.(*ast.CallExpr); ok {
			target = c.Fun
		}
	}
	id, ok := target.(*ast.Ident)
	return ok && (id.Name == "ng" || id.Name == "wantNG")
}

func pullTests(t *testing.T) (string, []string) {
	f := fixtureFile(t, "cmd/ixgotest/_data/iter/pull_test.go")
	var src strings.Builder
	src.WriteString(`package main
import ("fmt"; . "iter"; "runtime")
type T struct { runs string }
func(t *T) Helper(){}
func(t *T) Fatal(msg string){panic(msg)}
func(t *T) Fatalf(msg string,a ...any){panic(msg)}
func(t *T) Run(name string,fn func(*T)){fn(t);t.runs+=name}
`)
	var tests []string
	for _, d := range f.Decls {
		switch a := d.(type) {
		case *ast.GenDecl:
			if a.Tok == token.IMPORT {
				continue
			}
		case *ast.FuncDecl:
			name := a.Name.Name
			switch name {
			case "stableNumGoroutine":
				continue
			case "TestPull", "TestPull2":
				ast.Inspect(a.Body, func(n ast.Node) bool {
					if b, ok := n.(*ast.BlockStmt); ok {
						b.List = slices.DeleteFunc(b.List, goroutineProbe)
					}
					return true
				})
			}
			if strings.HasPrefix(name, "Test") {
				tests = append(tests, name)
				fmt.Fprintf(&src, "func Run%s()string{t:=new(T);%s(t);return t.runs}\n", name, name)
			}
		}
		if e := format.Node(&src, token.NewFileSet(), d); e != nil {
			t.Fatal(e)
		}
		src.WriteByte('\n')
	}
	if len(tests) != 12 {
		t.Fatalf("got %d tests, want 12", len(tests))
	}
	return strings.ReplaceAll(src.String(), "testing.T", "T"), tests
}

func TestReplayIterPull(t *testing.T) {
	src, tests := pullTests(t)
	// Only this fixture invokes Goexit, inside the test's own worker.
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
	ctx.RegisterExternal("runtime.Goexit", runtime.Goexit)
	ref := loadContext(t, ctx, src)
	p, e := compiler.Compile("main.go", src, nil)
	if e != nil {
		t.Fatal(e)
	}
	programs := []*x.Program{p, cachedProgram(t, p)}
	for _, name := range tests {
		t.Run(name, func(t *testing.T) {
			want := ""
			switch name {
			case "TestPull", "TestPull2":
				want = "0123"
			case "TestPullPanic", "TestPull2Panic", "TestPullGoexit", "TestPull2Goexit":
				want = "nextstop"
			}
			v, e := ref.RunFunc("Run" + name)
			if e != nil || v != want {
				t.Fatal("ixgo", v, e, want)
			}
			for loaded, q := range programs {
				for _, budget := range []int{limit, 1} {
					i, e := q.New()
					if e != nil {
						t.Fatal(e)
					}
					got, e := instructionCall(t, i, budget, "Run"+name)
					if e != nil || got.Interface() != v {
						t.Fatalf("loaded=%t budget=%d: %v %v, want %v", loaded != 0, budget, got.Interface(), e, v)
					}
				}
			}
		})
	}
}
