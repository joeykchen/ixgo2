package frontend_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLinkedSource(t *testing.T) {
	p := ixgotest.Compile(t, `import("example.test/lib"; _ "unsafe")
 //go:linkname add example.test/lib.sum
 func add(v ...int)int
 //go:linkname n example.test/lib.n
 var n int
 func run()int{
   f:=add
   n++
   if &n!=lib.Ptr(){panic("detached")}
   return lib.Read()*10+f(1,2)
 }`, x.Bindings{"example.test/lib": x.SourcePackage{"lib.go": `package lib
 var n=3
 func sum(v ...int)(out int){for _,n:= range v{out+=n};return}
 func Ptr()*int{return &n}
 func Read()int{return n}`}})
	for range 2 {
		i := ixgotest.New(t, p)
		if got := ixgotest.Invoke(t, i, "run").Int(); got != 43 {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "add", x.Int(2), x.Int(3)).Int(); got != 5 {
			t.Fatal(got)
		}
		if v, ok := i.Global("n"); !ok || v.Int() != 4 {
			t.Fatal(v)
		}
		if err := i.SetGlobal("n", x.Int(6)); err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "run").Int(); got != 73 {
			t.Fatal(got)
		}
	}
}

func TestRejectBadLink(t *testing.T) {
	hosts := x.Bindings{"lib": x.SourcePackage{"l.go": `package lib
 type S struct{n int}
 func (s *S)m(v int)int{return v}
 func f(n ...int)int{return n[0]}
 var n int`}}
	for _, tc := range []struct{ target, local, want string }{
		{"lib.f", "func a([]int)int", "incompatible"},
		{"lib.f", "func a(...int)string", "incompatible"},
		{"lib.f", "func a(...int)int{return 0}", "body"},
		{"lib.f", "var a int", "incompatible"},
		{"lib.n", "var a float64", "incompatible"},
		{"lib.(*S).m", "func a(*S,int)int", "incompatible"},
		{"lib.S.m", "func a(S,int)int", "missing function body"},
		{"lib.n", "var a int\n//go:linkname a lib.n", "duplicate"},
		{"lib.missing", "func a()", "missing function body"},
		{"runtime.GC", "func a()", "main.a missing function body"},
		{"other.V", "var a int", "unresolved link target other.V"},
	} {
		src := "package main\nimport(_ \"unsafe\";_ \"lib\")\ntype S struct{n string}\n//go:linkname a " + tc.target + "\n" + tc.local
		if _, err := compiler.Compile("a.go", src, hosts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s got %v", tc.target, tc.local, err)
		}
	}
}

func TestLinkedHostVariables(t *testing.T) {
	n, visible := 2, 3
	flag, text, flt, byteVal := false, "a", 1.5, byte(1)
	p := ixgotest.Compile(t, `import("data";_ "unsafe")
 //go:linkname value data.N
 var value int
 //go:linkname read data.Read
 func read()int
 func run()int{
  p:=&value
  f:=func(){ *p+=read(); data.Flag=!data.Flag;data.S+="b";data.F*=2;data.B+=2 }
  f()
  data.N++
  return value*10+data.N
 }`, x.Bindings{
		"data.N":    x.LinkBinding{Default: &visible, Target: &n},
		"data.Read": x.LinkBinding{Default: func() int { return -1 }, Target: func() int { return 5 }},
		"data.S":    &text, "data.B": &byteVal, "data.Flag": &flag, "data.F": &flt,
	})
	i := ixgotest.New(t, p)
	if got := ixgotest.Invoke(t, i, "run").Int(); got != 74 || n != 7 || visible != 4 || text != "ab" || !flag || flt != 3 || byteVal != 3 {
		t.Fatalf("got %d, vars %v", got, []any{n, visible, text, flag, flt, byteVal})
	}
	if got := ixgotest.Invoke(t, i, "read").Int(); got != 5 {
		t.Fatal(got)
	}
	for _, h := range []any{(*int)(nil), x.LinkBinding{Default: &n, Target: &text}, x.LinkBinding{Default: func() int { return 1 }, Target: func() bool { return true }}} {
		if _, err := compiler.Compile("bad.go", "package main", x.Bindings{"data.N": h}); err == nil {
			t.Fatal("accepted incompatible or missing binding")
		}
	}
}

func TestLinkedStandardLibrary(t *testing.T) {
	p := ixgotest.Compile(t, `import ("os";"bytes";_ "unsafe";_ "strings")
	//go:linkname out os.Stdout
	var out *os.File
	//go:linkname join strings.Join
	func join([]string,string)string
	//go:linkname write bytes.(*Buffer).Write
	func write(*bytes.Buffer,[]byte)(int,error)
	func run()bool{
		if out==nil || out==os.Stdin || out==os.Stderr || &out!=&os.Stdout{return false}
		var zero os.File
		if zero!=(os.File{}) || zero==*out || *out==*os.Stderr{return false}
		out=os.Stderr
		if os.Stdout!=os.Stderr{return false}
		os.Stdout=nil
		var b bytes.Buffer
		f:=write
		msg:=join([]string{"a","b"},"/")
		n,err:=f(&b,[]byte(msg))
		if out!=nil||err!=nil||n!=3||b.String()!="a/b"{return false}
		_,err=write(&b,[]byte("!"))
		return err==nil&&b.String()=="a/b!"&&join(nil,"")==""
	}`, nil)
	if _, ok := ixgotest.New(t, p).Global("out"); ok {
		t.Fatal("exposed script file")
	}
	ixgotest.CheckScheduled(t, p, true)
}

func TestStandardStreamsAreOpaque(t *testing.T) {
	for _, src := range []string{
		"var _=os.Open",
		"var _=os.Stdout.Write",
		"var _=os.Stdout.file",
		"var _=os.File{nil}",
		"//go:linkname fake os.(*File).Write\nfunc fake(*os.File,[]byte)(int,error)",
		"//go:linkname bad os.Stdout\nvar bad os.File",
	} {
		if _, err := compiler.Compile("bad.go", "package p\nimport (\"os\";_ \"unsafe\")\n"+src, nil); err == nil {
			t.Fatalf("accepted %s", src)
		}
	}
}

func TestParseLinkname(t *testing.T) {
	fs := token.NewFileSet()
	parse := func(name, src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(fs, name, "package p\n"+src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	a := parse("a.go", `import _ "unsafe"
	//go:linkname ready
	func ready(){}
	//go:linkname f example.org/path.(*R).Read
	func f()
	//go:linknames ignored
	`)
	b := parse("b.go", `import _ "unsafe"
	//go:linkname b example.org/path.B
	var (a,b int)
	`)
	links, err := compiler.ParseLinkname(fs, "site/p", []*ast.File{a, b})
	want := []compiler.Linkname{
		{Pos: a.Comments[1].Pos(), Kind: ast.Fun, PkgPath: "site/p", Name: "f", Target: "example.org/path.(*R).Read"},
		{Pos: b.Comments[0].Pos(), Kind: ast.Var, PkgPath: "site/p", Name: "b", Target: "example.org/path.B"},
	}
	if err != nil || !slices.Equal(links, want) {
		t.Fatalf("%+v, %v", links, err)
	}
	if _, err := compiler.CompileAST(fs, a, nil); err == nil || err.Error() != "a.go:6:7: p.f missing function body" {
		t.Fatal(err)
	}
	for _, name := range []string{"T", "m", "missing", "constant", "inside"} {
		file := parse("bad.go", "import _ \"unsafe\"\n//go:linkname "+name+" other.F\ntype T int;const constant=1;func(T)m(){var inside int}")
		if _, err := compiler.ParseLinkname(fs, "p", []*ast.File{file}); err == nil || !strings.Contains(err.Error(), "bad.go:3:1: //go:linkname must refer") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
