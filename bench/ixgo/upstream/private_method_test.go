package upstream

import (
	"go/types"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const distinctTest = "TestExtractMethodSetDistinctUnexportedMethods"

func TestReplayPrivateMethods(t *testing.T) {
	report := scanCorpus(t)
	var packages []string
	for _, s := range report.Scripts {
		if s.Path != "xtypes_test.go" || s.Test != distinctTest {
			continue
		}
		packages = append(packages, s.Package)
		r := replay(s, report)
		if len(r.Calls) != 1 {
			t.Fatalf("%s: %+v", s.Package, r)
		}
		c := r.Calls[0]
		switch s.Package {
		case "a":
			if c.Name != "InvokeA[host]" || c.Status != "panic_match" || c.Reference.Failure != panicPayload("called a.m") {
				t.Fatal(c)
			}
		case "b":
			if c.Name != "InvokeB[host]" || c.Status != "match" || !slices.Equal(c.Reference.Values, []string{typedValue(true, 1)}) {
				t.Fatal(c)
			}
		case "main":
			if c.Name != "main" || c.Status != "match" {
				t.Fatal(c)
			}
		}
	}
	slices.Sort(packages)
	if !slices.Equal(packages, []string{"a", "b", "main"}) {
		t.Fatal(packages)
	}
}

func privateMethodPackages(t *testing.T) (*ixgo.Context, ixgo2.Bindings, string) {
	t.Helper()
	report := scanCorpus(t)
	s := mainScript(t, report, "xtypes_test.go", distinctTest)
	ctx := ixgo.NewContext(ixgo.DisableCustomBuiltin)
	var f replayFixture
	hosts := ixgo2.Bindings{}
	if err := f.attachImports(s, report, hosts); err != nil {
		t.Fatal(err)
	}
	if err := f.register(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, hosts, s.Source
}

func TestReplayPrivateMethodIdentity(t *testing.T) {
	ctx, hosts, src := privateMethodPackages(t)
	pkg, err := ctx.LoadFile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	b := pkg.Prog.ImportedPackage("test/b")
	if b == nil || b.Type("T") == nil {
		t.Fatal("missing test/b.T")
	}
	typ := b.Type("T").Type()
	set := types.NewMethodSet(typ)
	var names []string
	for method := range set.Methods() {
		names = append(names, method.Obj().Id())
	}
	if !slices.Equal(names, []string{"test/a.m", "test/b.m"}) {
		t.Fatal(names)
	}

	// Test each side of the promoted dispatch using the original import paths.
	hosts["test/a"].(ixgo2.SourcePackage)["invoke.go"] = `package a
 func Invoke(i I) {i.m()}`
	hosts["test/b"].(ixgo2.SourcePackage)["check.go"] = `package b
 func Accept(v any)bool{_,ok:=v.(interface{m()});return ok}`
	const check = `package main
 import ("test/a";"test/b")
 func Check()(msg string){
 if b.Accept(a.T{})||!b.Accept(b.T{}){panic("unqualified private method")}
 defer func(){if v:=recover();v!=nil{msg=v.(string)}}()
 a.Invoke(b.T{})
 return
 }`
	checkTypeProbe(t, map[string]string{"main.go": src, "check.go": check}, hosts, "called a.m")
}

func TestReplayPrivateMethodReflection(t *testing.T) {
	ctx, hosts, src := privateMethodPackages(t)
	const check = `package main
 import ("reflect";"test/a";"test/b")
 func Check(op int)(msg string) {
  defer func(){if x:=recover();x!=nil{msg=x.(string)}}()
  var i a.I=b.T{}
  if op==5{i=nil}
  r:=reflect.ValueOf(&i).Elem()
  m:=r.MethodByName("m")
  switch op{
  case 0:
   if !m.IsValid() || m.IsNil() || !m.CanInterface() || m.Kind()!=reflect.Func {return "invalid"}
   if r.Method(0).Type()!=m.Type() || m.Type()!=r.Type().Method(0).Type {return "wrong signature"}
   if reflect.ValueOf(b.T{}).MethodByName("m").IsValid(){return "visibility"}
   return m.Type().String()
  case 1:m.Interface()
  case 2:r.Method(0).Call(nil)
  case 3:m.CallSlice(nil)
  case 4:m.Pointer()
  case 6:return r.Type().Method(0).PkgPath
  }
  return "unexpected success"
 }`
	files := map[string]string{"main.go": src, "check.go": check}
	ref, err := loadReferenceFiles(ctx, "main", files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	p, err := compiler.CompileFiles(files, hosts)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{
		"func()",
		"reflect: Interface of unexported method",
		"reflect: Call of unexported method",
		"reflect: CallSlice of unexported method",
		"reflect: Interface of unexported method",
		"reflect: Method on nil interface value",
	}
	for n, want := range expected {
		if v, err := ref.RunFunc("Check", n); err != nil || v != want {
			t.Fatalf("ixgo op %d got %v (%v), want %q", n, v, err, want)
		}
	}
	// Reflection in the reference can report either package for m.
	// Keep the declaring package of a.I.m as a separate invariant.
	expected = append(expected, "test/a")
	for _, q := range []*ixgo2.Program{p, cachedProgram(t, p)} {
		i, err := q.New()
		if err != nil {
			t.Fatal(err)
		}
		for _, budget := range []int{limit, 1} {
			for n, want := range expected {
				v, err := instructionCall(t, i, budget, "Check", ixgo2.Int(n))
				if err != nil || v.Interface() != want {
					t.Fatalf("ixgo2 op %d budget %d got %v (%v), want %q", n, budget, v, err, want)
				}
			}
		}
	}
}
