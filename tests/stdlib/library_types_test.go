package stdlib_test

import (
	"go/token"
	"io/fs"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImportedFunctionType(t *testing.T) {
	p := ixgotest.Compile(t, `import ("path/filepath";"os";"io/fs";"reflect")
	type Wrap[A any] struct{}
	type Visitor = filepath.WalkFunc
	func visit(s string,info fs.FileInfo,err error)error{
		if s!="root" || info!=nil {panic("bad args")}
		return err
	}
	func run()string{
		var f Visitor = visit
		var g func(string,os.FileInfo,error)error = f
		if g("root",nil,nil)!=nil {panic("error")}
		t:=reflect.TypeOf(f)
		if t.PkgPath()!="path/filepath"||t.Name()!="WalkFunc"||t.Comparable(){panic("metadata")}
		return reflect.TypeOf(Wrap[Visitor]{}).String()
	}`, nil)
	if got := ixgotest.Run(t, p, "run").Text(); got != "main.Wrap[path/filepath.WalkFunc]" {
		t.Fatal(got)
	}
	for _, sig := range []string{"func(string,any,error)error", "func(string,fs.FileInfo,error)bool", "func(fs.FileInfo,error)error"} {
		if _, err := compiler.Compile("invalid.go", `package p;import("path/filepath";"io/fs"); var _ fs.FileInfo; var f `+sig+`;var g filepath.WalkFunc=f`, nil); err == nil {
			t.Fatalf("accepted %s", sig)
		}
	}
}

func TestFileModeMethods(t *testing.T) {
	p := ixgotest.Compile(t, `import("os";"io/fs";"reflect")
	type Dir interface{IsDir() bool; Type() fs.FileMode; String() string}
	type W struct { Prefix string;os.FileMode; After uint32 }
	func run()string{
		const mode = os.FileMode(1<<31|0751)
		w:=&W{"prefix",mode,17}
		var x Dir=w
		ptr:=w.String
		name:=os.FileMode.String
		w.FileMode=fs.FileMode(0600)
		if !w.IsRegular()||x.IsDir()||x.Type()!=0||mode.Perm()!=0751||!mode.IsDir()||mode.Type()!=1<<31{panic("mode")}
		if ptr()!=name(mode)||x.String()!=name(0600){panic("receiver")}
		var boxed any=mode
		v,ok:=boxed.(fs.FileMode)
		if !ok||v!=mode||reflect.TypeOf(mode).String()!="fs.FileMode"||reflect.TypeOf(mode).PkgPath()!="io/fs"{panic("identity")}
		return ptr()+" "+x.String()
	}`, nil)
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "run")
	want := (fs.ModeDir | 0751).String() + " " + fs.FileMode(0600).String()
	for _, b := range []int{1, 1000} {
		f.Budget = b
		v, err := f.Call()
		for n := 0; n < 500 && err == x.ErrBudget; n++ {
			v, err = f.Resume()
		}
		if err != nil || v.Interface() != want {
			t.Fatalf("budget %d: %v %v", b, v.Interface(), err)
		}
	}
}

func TestReadOnlyLibraryTypes(t *testing.T) {
	for _, name := range []string{"go/token.FileSet", "os.FileMode", "path/filepath.WalkFunc", "reflect.Type", "io/fs.FileInfo"} {
		if _, err := compiler.Compile("bad.go", "package p", x.Bindings{name: 1}); err == nil {
			t.Fatalf("replaced %s", name)
		}
	}
}

func TestFileTypeImportsDoNotGrantFileAccess(t *testing.T) {
	for _, src := range []string{
		`import "os";var f=os.Open`, `import "path/filepath";var f=filepath.Walk`, `import "io/fs";var f=fs.ReadFile`,
	} {
		if _, err := compiler.Compile("bad.go", "package p;"+src, nil); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestFileSetType(t *testing.T) {
	p := ixgotest.Compile(t, `import ("go/token";"reflect";"unsafe")
	type Alias=token.FileSet
	type Box[T any] struct{P *T}
	type Checker struct{}
	func (*Checker) Zero(p *token.FileSet)bool{return p!=nil&&*p==(token.FileSet{})}
	func run()(string,string,int){
		var x token.FileSet
		var absent *token.FileSet
		a,b:=new(token.FileSet),new(Alias)
		if a==b || absent!=nil || !new(Checker).Zero(a) || *a!=x {panic("pointer identity")}
		if _,ok:=any(a).(*Alias);!ok{panic("alias")}
		if _,ok:=any(a).(*struct{});ok{panic("type identity")}
		t:=reflect.TypeOf(x)
		if t.Name()!="FileSet" || t.PkgPath()!="go/token" || !t.Comparable(){panic("named type")}
		if reflect.ValueOf(&x).Elem().Field(0).CanSet(){panic("private field")}
		fields:=""
		for i:=0;i<t.NumField();i++{
			f:=t.Field(i)
			fields+=f.PkgPath+"."+f.Name+":"+f.Type.String()+";"
		}
		return reflect.TypeOf(Box[Alias]{b}).String(),fields,int(unsafe.Sizeof(x))
	}`, nil)
	typ := reflect.TypeFor[token.FileSet]()
	fields := ""
	for i := range typ.NumField() {
		f := typ.Field(i)
		fields += f.PkgPath + "." + f.Name + ":" + f.Type.String() + ";"
	}
	want := []any{"main.Box[go/token.FileSet]", fields, int(typ.Size())}
	if v := ixgotest.Run(t, p, "run").Interface(); !reflect.DeepEqual(v, want) {
		t.Fatalf("%v want %v", v, want)
	}
	for _, expr := range []string{"token.NewFileSet", "new(token.FileSet).Base", "token.FileSet{base:42}", "token.FileSet{}.last"} {
		if _, err := compiler.Compile("bad.go", `package p;import "go/token";var _=`+expr, nil); err == nil {
			t.Fatalf("accepted %s", expr)
		}
	}
}
