package stdlib_test

import (
	"embed"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/testdata/base"
	"github.com/joeykchen/ixgo2/stdlib/testdata/collections"
	commoncase "github.com/joeykchen/ixgo2/stdlib/testdata/common"
	extendedcase "github.com/joeykchen/ixgo2/stdlib/testdata/extended"
	"github.com/joeykchen/ixgo2/stdlib/xgolib"
)

//go:embed testdata/*/*.go
var scripts embed.FS

func TestLibraryBindings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bindings func() x.Bindings
		run      func() string
		want     string
	}{
		{"base", func() x.Bindings { return nil }, base.Run, "abcd界 xy"},
		{"collections", common.Bindings, collections.Run, "ok"},
		{"common", common.Bindings, commoncase.Run, "p%2Fa+b%2F42"},
		{"extended", extended.Bindings, extendedcase.Run, "demo OK 42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.run(); got != tc.want {
				t.Fatalf("native Go returned %q", got)
			}
			data, err := scripts.ReadFile("testdata/" + tc.name + "/" + tc.name + ".go")
			if err != nil {
				t.Fatal(err)
			}
			p, err := compiler.Compile(tc.name+".go", string(data), tc.bindings())
			if err != nil {
				t.Fatal(err)
			}
			wire, err := x.MarshalBytecode(p)
			if err != nil {
				t.Fatal(err)
			}
			q, err := (x.LoadOptions{}).LoadBytecode(wire, tc.bindings())
			if err != nil {
				t.Fatal(err)
			}
			for _, program := range []*x.Program{p, q} {
				instance, err := program.New()
				if err != nil {
					t.Fatal(err)
				}
				f, err := instance.Bind("Run")
				if err != nil {
					t.Fatal(err)
				}
				if got, err := f.Call(); err != nil || got.Text() != tc.want {
					t.Fatalf("got %v, %v, want %q", got, err, tc.want)
				}
			}
		})
	}
}

func TestXGoLibrary(t *testing.T) {
	b := xgolib.Bindings()
	for _, key := range []string{"encoding/json.Valid", "sort.Search", "strings.Map", "strings.ReplaceAll",
		"strconv.ParseFloat", "strconv.Quote", "strconv.FormatInt", "github.com/qiniu/x/stringslice.Capitalize",
		"github.com/qiniu/x/stringutil.Capitalize", "github.com/qiniu/x/stringutil.Concat"} {
		if b[key] == nil {
			t.Errorf("missing %s", key)
		}
	}
	for _, key := range []string{"os.Open", "regexp.Compile", "encoding/json.Unmarshal", "sort.Slice", "math/rand.Int",
		"strings.Split", "strings.Builder", "strings.Lines", "strconv.ErrSyntax", "github.com/qiniu/x/stringutil.String"} {
		if _, ok := b[key]; ok {
			t.Errorf("unexpected %s", key)
		}
	}
	ixgotest.CheckBoundString(t, `
import (
    "github.com/qiniu/x/stringutil"
    "sort"
    "strconv"
)
func run() string {
    v := []int{2,4}
    sort.Ints(v)
    return stringutil.Concat(strconv.Itoa(v[1]), strconv.Itoa(v[0]))
}`, b, "42")
	delete(b, "strconv.Itoa")
	if xgolib.Bindings()["strconv.Itoa"] == nil || common.Bindings()["strconv.Itoa"] == nil {
		t.Fatal("editing one host changed shared defaults")
	}
}

func TestSharedBindings(t *testing.T) {
	b := common.Bindings()
	delete(b, "unicode.IsLetter")
	b["unicode.IsDigit"] = nil
	// Both predicates use the same adapter. The second table must retain
	// its own entries and each predicate must invoke its original target.
	ixgotest.CheckBoundString(t, `
import (
	"path"
	"strconv"
	"strings"
	"unicode"
)
func run() string {
	if !unicode.IsLetter('界') || unicode.IsDigit('界') || !unicode.IsDigit('2') { return "predicate" }
	if _, err := strconv.Atoi("x"); err == nil { return "error" }
	return path.Join(strings.SplitAfter("a/b", "/")...)
}`, common.Bindings(), "a/b")
}

func TestReplaceableErrorPackage(t *testing.T) {
	// An explicit source package can have different private declarations.
	_, err := compiler.Compile("main.go", `package p; import "errors"; func Run() int {return errors.Code()}`, x.Bindings{
		"errors": x.SourcePackage{"errors.go": `package errors; var nativeUnwrap = 42; func Code()int{return nativeUnwrap}`},
	})
	if err != nil {
		t.Fatal(err)
	}
}
