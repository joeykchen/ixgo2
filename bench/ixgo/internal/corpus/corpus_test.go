package corpus

import (
	"reflect"
	"testing"
	"testing/fstest"
)

func TestScan(t *testing.T) {
	root := fstest.MapFS{
		"defs_test.go": {Data: []byte("package p; const prefix = \"package main; \"")},
		"input_test.go": {Data: []byte(`package p
import "unavailable"
func TestOne() {
	const body = "func main() {}"
	unavailable.Run(prefix + (body))
}
func TestTwo() { run("package main; func main() {}") }
func Testlower() { run("package main; func main(") }
func (T) TestMethod() { run("package other; func (T) main(){}") }
func helper(dynamic string) { run("package main; func main(){}" + dynamic) }
`)},
		"sub/input_test.go": {Data: []byte(`package p
func TestCount() {
	const prefix = "package other; "
	run(prefix + "func main(n int) int { return n }")
}`)},
		"ignored.go": {Data: []byte("invalid")},
	}
	got, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Location{{"input_test.go", "TestOne", 3}, {"input_test.go", "TestTwo", 7}, {"sub/input_test.go", "TestCount", 2}}
	if len(got.Files) != 3 || !reflect.DeepEqual(got.Tests, want) || !reflect.DeepEqual(got.Directories, map[string]int{".": 2, "sub": 1}) {
		t.Fatalf("unexpected inventory: %+v", got)
	}
	if len(got.Scripts) != 3 {
		t.Fatalf("unexpected scripts: %+v", got.Scripts)
	}
	a, b, c := got.Scripts[0], got.Scripts[1], got.Scripts[2]
	want[0].Line = 5
	if !reflect.DeepEqual(a.Locations, want[:2]) || a.Location != want[0] || a.Source != "package main; func main() {}" || !a.HasMain || !a.NoArgs || !a.NoResults {
		t.Fatalf("unexpected merged script: %+v", a)
	}
	if b.HasMain || b.Package != "other" || !c.HasMain || c.NoArgs || c.NoResults || c.Package != "other" {
		t.Fatalf("wrong main metadata: %+v, %+v", b, c)
	}
}

func TestTestdataList(t *testing.T) {
	root := fstest.MapFS{
		"interp_test.go": {Data: []byte(`package p
const name = "input.go"
var testdataTests = []string{name, "input.go"}`)},
		"testdata/input.go":   {Data: []byte("package main; func main() int {return 0}")},
		"testdata/ignored.go": {Data: []byte("invalid")},
	}
	got, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Scripts) != 1 {
		t.Fatalf("unexpected scripts: %+v", got.Scripts)
	}
	s := got.Scripts[0]
	if !s.Testdata || s.Path != "testdata/input.go" || len(s.Locations) != 1 || !s.HasMain || !s.NoArgs || s.NoResults {
		t.Fatalf("unexpected testdata script: %+v", s)
	}
	delete(root, "testdata/input.go")
	if _, err := Scan(root); err == nil {
		t.Fatal("missing testdata entry was silently dropped")
	}
}

func TestOperatorTemplates(t *testing.T) {
	root := fstest.MapFS{"interp_test.go": {Data: []byte(`package p
import "strings"
func TestBinOpMatrix() {
	const code = "package main; type A $a; type B $b; func main(){}"
	names := []string{"int", "uint"}
	for _, a := range names {
		for _, b := range names {
			r := strings.NewReplacer("$a", "="+a, "$b", b)
			src := r.Replace(code)
			_, err := runner.RunFile("input.go", src)
			if err != nil { t.Fatal(err) }
		}
	}
}
func TestUnOpVector() {
	body := "package p; type A $a; type B $a"
	unused := strings.Replace(body, "$a", "float32", -1)
	for _, v := range []string{"int8", "int16"} {
		src := strings.Replace(body, "$a", v, -1)
		_, err := runner.RunFile("input.go", src)
	}
	if runtimeChoice() {
		src := strings.Replace(body, "$a", "float64", -1)
		_, err := runner.RunFile("input.go", src)
	}
}`)}}
	r, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"package main; type A =int; type B int; func main(){}",
		"package main; type A =int; type B uint; func main(){}",
		"package main; type A =uint; type B int; func main(){}",
		"package main; type A =uint; type B uint; func main(){}",
		"package p; type A int8; type B int8",
		"package p; type A int16; type B int16",
	}
	if len(r.Scripts) != len(want) {
		t.Fatalf("scripts: %+v", r.Scripts)
	}
	for i, w := range want {
		s := r.Scripts[i]
		line := 9
		if i >= 4 {
			line = 19
		}
		if !s.Template || s.Line != line || s.Source != w {
			t.Errorf("script %d: %+v", i, s)
		}
	}
}

func TestReceiverTemplates(t *testing.T) {
	const raw = "package main; type Number BASE"
	root := fstest.MapFS{"interp_memo_test.go": {Data: []byte(`package p
func TestInterpreterReceiverInput(t *testing.T) {
    for _, kind := range []string{"int8", "float64"} {
        t.Run(kind, func(t *testing.T) {
            ignored := strings.ReplaceAll("package main; type Unused BASE", "BASE", kind)
            src := strings.ReplaceAll("` + raw + `", "BASE", kind)
            left, right := loadMainMemoPair(t, []byte(src))
        })
    }
}`)}}
	got, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Instance{{"int8", "package main; type Number int8"}, {"float64", "package main; type Number float64"}}
	if len(got.Scripts) != 2 || len(got.Scripts[0].Receivers) != 0 || got.Scripts[1].Source != raw || !reflect.DeepEqual(got.Scripts[1].Receivers, want) {
		t.Fatalf("unexpected receiver sources: %+v", got.Scripts)
	}
}

func TestReceiverInlineReplacement(t *testing.T) {
	root := fstest.MapFS{"interp_memo_test.go": {Data: []byte(`package p
func TestInterpreterReceiverInline(t *testing.T){
 for _,kind:=range []string{"int16","uint8"}{
  src:="package main; type Rec struct{ n T }"
  a,b:=loadMainMemoPair(t,[]byte(strings.ReplaceAll(src,"T",kind)))
 }
}`)}}
	got, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Instance{{"int16", "package main; type Rec struct{ n int16 }"}, {"uint8", "package main; type Rec struct{ n uint8 }"}}
	if len(got.Scripts) != 1 || !reflect.DeepEqual(got.Scripts[0].Receivers, want) {
		t.Fatal(got.Scripts)
	}
}

func TestBlockTemplates(t *testing.T) {
	root := fstest.MapFS{"interp_test.go": {Data: []byte(`package p
func TestOpTypeChange3(){
 body:="package main; type T $kind"
 kind:="int"
 {kind:="bool";_,err:=ctx.RunFile("file.go",strings.Replace(body,"$kind",kind,-1))}
 {_,err:=ctx.RunFile("file.go",strings.Replace(body,"$kind",kind,-1))}
}`)}}
	report, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Scripts) != 2 || report.Scripts[0].Source != "package main; type T bool" || report.Scripts[1].Source != "package main; type T int" {
		t.Fatal(report.Scripts)
	}
}

func TestSCCPInputs(t *testing.T) {
	const src = "transform/sccp/testdata/sccp/example/in.go"
	root := fstest.MapFS{
		"transform/sccp/golden_test.go": {Data: []byte("package p;func TestSCCPGoGolden(){}")},
		src:                             {Data: []byte("package test; func target()int{return 1}")},
		"transform/sccp/testdata/sccp/example/out.txt": {Data: []byte("package test;func unexpected(){}")},
	}
	r, err := Scan(root)
	if err != nil || len(r.Scripts) != 1 || r.Scripts[0].Path != src || r.Scripts[0].Testdata {
		t.Fatal(r, err)
	}
	delete(root, src)
	if _, err := Scan(root); err == nil {
		t.Fatal("missing in.go ignored")
	}
}

func TestPromotedTemplates(t *testing.T) {
	const input = `package p
import "fmt"
func TestPromotedMethodLayoutOne() { promotedWrapperSrc("a int", "123", 11) }
func TestPromotedMethodLayoutTwo(unknown string) {
 promotedWrapperSrc("a int", "123", 11)
 promotedWrapperSrc("a int", unknown, 22)
}
func promotedWrapperSrc(fields,prefix string,mode int) string {
 return fmt.Sprintf("package main; type S struct{%s};var _,_,_,_,_=%s,%d,%s,%d,%d",fields,prefix,mode,prefix,mode,mode)
}
func TestInterpretedPromotedMethodSharing(){
 const src="package main; const V=%q"
 load:=func(prefix string)string{return fmt.Sprintf(src,prefix)}
 load("test")
}
`
	r, err := Scan(fstest.MapFS{"interp_test.go": {Data: []byte(input)}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range r.Scripts {
		if s.Template {
			got = append(got, s.Source)
		}
	}
	if !reflect.DeepEqual(got, []string{"package main; type S struct{a int};var _,_,_,_,_=123,11,123,11,11", `package main; const V="test"`}) || len(r.Scripts[0].Locations) != 2 {
		t.Fatal(r.Scripts)
	}
}

func TestPatchFiles(t *testing.T) {
	const src = "package main;func main(){}"
	root := fstest.MapFS{
		"test/patch/foo/main_test.go": {Data: []byte("package main;func TestPatch(){os.ReadFile(\"main.go\")}")},
		"test/patch/foo/main.go":      {Data: []byte(src)},
		"test/patch/new/main_test.go": {Data: []byte("//go:build go1.999\n\npackage main;func TestPatch(){}")},
		"other/main_test.go":          {Data: []byte("package main;func TestPatch(){}")},
	}
	r, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Scripts) != 1 || r.Scripts[0].Source != src || r.Scripts[0].Path != "test/patch/foo/main.go" || r.Scripts[0].Test != "TestPatch" {
		t.Fatal(r.Scripts)
	}
	delete(root, "test/patch/foo/main.go")
	if _, err := Scan(root); err == nil {
		t.Fatal("missing input")
	}
}
