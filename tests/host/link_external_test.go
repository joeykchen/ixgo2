package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLinkOnlyFunctions(t *testing.T) {
	pkg := x.SourcePackage{"p.go": "package lib;func F()int{return 1}"}
	src := `import ("lib";_ "unsafe")
    //go:linkname alias lib.F
    func alias()int
    //go:linkname private lib.hidden
    func private(n int)int
    func run()int{ fn:=alias; return lib.F()*100+fn()*10+private(2) }
    `
	for _, n := range []int{2, 4} {
		p := ixgotest.Compile(t, src, x.Bindings{
			"lib":        pkg,
			"lib.F":      x.LinkBinding{Target: func() int { return n }},
			"lib.hidden": x.LinkBinding{Target: func(v int) int { return v + 1 }},
		})
		runDirect(t, p, 103+n*10)
	}
}

func TestLinkOnlyGuards(t *testing.T) {
	direct := x.DirectFunc(func(x.FunctionCall) x.Value { return x.Int(2) })
	for _, tc := range []struct {
		name, decl, want string
		fn               any
	}{
		{"lib.F", "func f()string", "incompatible", direct},
		{"lib.F", "func f()int", "incompatible", func() bool { return true }},
		{"lib.F", "func f()int{return 1}", "has a body", direct},
		{"lib.Var", "func f()int", "incompatible", direct},
		{"lib.Missing", "func f()int\n//go:linkname g lib.Missing\nfunc g(v int)int", "incompatible", direct},
		{"lib.Missing", "func f()int\nfunc run()int{return lib.Missing()}", "undefined", direct},
		{"lib.Missing", "func f()int", "nil", x.DirectFunc(nil)},
		{"other.F", "func f()int", "unresolved", direct},
		{"unsafe.X", "func f()int", "unresolved", direct},
		{"os.Exit", "func f()int", "reserved", direct},
	} {
		src := "package main\nimport(_ \"unsafe\";_ \"lib\")\n//go:linkname f " + tc.name + "\n" + tc.decl
		if strings.Contains(tc.decl, "lib.Missing()") {
			src = strings.Replace(src, `_ "lib"`, `"lib"`, 1)
		}
		_, err := compiler.Compile("x.go", src, x.Bindings{
			"lib":   x.SourcePackage{"lib.go": "package lib;func F()int{return 1};var Var int"},
			tc.name: x.LinkBinding{Target: tc.fn},
		})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s %s: got %v, want %s", tc.name, tc.decl, err, tc.want)
		}
	}
}

// A dependency can cache the default selector's wrapper before the root
// package resolves its aliases. That wrapper must not shadow Target.
func TestLinkCachedSelector(t *testing.T) {
	p := ixgotest.Compile(t, `import (_ "unsafe";"lib";"helper")
 //go:linkname alias lib.F
 func alias()int
 func run()int{return helper.Read()*100+lib.F()*10+alias()}`, x.Bindings{
		"helper": x.SourcePackage{"h.go": `package helper;import "lib";var Read=lib.F`},
		"lib.F":  x.LinkBinding{Default: func() int { return 1 }, Target: func() int { return 2 }},
	})
	runDirect(t, p, 112)
}
