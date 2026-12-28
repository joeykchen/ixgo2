package main

import (
	"bytes"
	"errors"
	"go/types"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/host"
	fixture "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/host/v2"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Compile checked-in output to exercise the real ABI on both native and
// Wasm test runners. Regenerate in memory so stale output fails the test.
func checkGeneratedHost(t *testing.T, path string) xgofront.Packages {
	t.Helper()
	api, err := os.ReadFile("testdata/host/v2/api.go")
	if err != nil {
		t.Fatal(err)
	}
	imports := xgofront.Packages{path: checkPackage(t, path, string(api), nil)}
	var diagnostics strings.Builder
	m, err := discoverManifest("host", imports, []string{path}, nil, false, &diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostics.String(), "Skip: unsupported parameter 1") {
		t.Fatal(diagnostics.String())
	}
	m.Bindings = append(m.Bindings, packageBindings{Path: path, ProxyTypes: map[string][]string{"Counter": {"Add__0", "Add__1", "Read", "Bytes"}}})
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/host/bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("stale generated bindings:\n%s", got)
	}
	return imports
}

func TestGeneratedBindings(t *testing.T) {
	const path = "github.com/joeykchen/ixgo2/cmd/ixgo2gen/testdata/host/v2"
	imports := checkGeneratedHost(t, path)
	const script = `package main
import "` + path + `"
type Player struct{ f.Counter }
func Run() bool {
	var p Player
	p.Add(38)
	q := p
	q.Add("test")
	var other Player
	var missing *f.Counter
	var r interface{ Read() int } = &q
	if p.Read() != 42 || r.Read() != 42 || other.Read() != 0 || missing.Read() != -1 {return false}
	if p.Bytes(nil) != nil {return false}
	bytes := []byte{1}
	if p.Bytes(bytes)[0] != 43 || bytes[0] != 43 {return false}
	data := []byte{4}
	n, b, x, z, sum, err := f.Convert(1, data, 2, 3i, 10, 11)
	if n != 2 || b[0] != 5 || data[0] != 5 || x != 3 || z != 1+3i || sum != 21 || err != nil {return false}
	values := map[string]int{"x": 6}
	m := f.Update(values)
	m["x"]++
	a := [2]int{3, 4}
	b2 := f.Copy(a)
	if f.Visit(nil) || !f.Visit(func() { a[1]++ }) || a[1] != 5 {return false}
	if !f.Relay(5, func(x any, values ...uint16) ([]uint16, any, error) {
		if values != nil { values[0]++ }
		return values, x, nil
	}) {return false}
	count := 10
	f.Hold(
		func(s string, n int, e error) (string, int, error) { count += n; return s, count, e },
		func(s string, n int, e error) (string, int, error) { count -= n; return s, count, e },
	)
	return a[0] == 3 && b2[0] == 4 && values["x"] == 8 && f.Apply(func(n int) int {return sum*n}) == 42
}`
	src, err := (xgofront.Config{Importer: imports}).AST(map[string][]byte{"main.xgo": []byte(script)})
	if err != nil {
		t.Fatal(err)
	}
	p, err := compiler.CompileAST(src.Fset, src.File, host.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	q := ixgotest.Rebind(t, p, host.Bindings())
	defer fixture.Hold(nil, nil)
	// Interleave two instances after both calls have returned. Each pair
	// shares a local count and remains independent of the other instance.
	left, right := installCallbacks(t, p)
	first, second := installCallbacks(t, q)
	expectedErr := errors.New("callback value")
	for _, step := range []struct {
		fn           fixture.Handler
		amount, want int
		err          error
	}{
		{left, 5, 15, nil}, {second, 2, 8, expectedErr}, {right, 4, 11, expectedErr},
		{first, 7, 15, nil}, {left, 1, 12, nil},
	} {
		got, v, e := step.fn("event", step.amount, step.err)
		if got != "event" || v != step.want || e != step.err {
			t.Fatalf("returned %q, %d, %v; want event, %d, %v", got, v, e, step.want, step.err)
		}
	}
}

func installCallbacks(t *testing.T, p *ixgo2.Program) (fixture.Handler, fixture.Handler) {
	t.Helper()
	if !ixgotest.Run(t, p, "Run").Bool() {
		t.Fatal("Run() returned false")
	}
	return fixture.Saved[0], fixture.Saved[1]
}

func TestUnsupportedFunctionSignatures(t *testing.T) {
	pkg := checkPackage(t, "example.com/api", `package api
 type ID int
 func Named(ID)
 func Generic[T any](T) {}
 func Object()(*ID, error)
 func BadMap(map[int8]int)
 func BadSlice([]complex64)
 func BadArray([2]any)
 func Callback(func(func(string)))
 `, nil)
	for _, test := range []struct{ name, part string }{
		{"Named", "parameter 1"}, {"Generic", "non-generic"}, {"Object", "result 1"},
		{"BadMap", "map[int8]int"}, {"BadSlice", "[]complex64"}, {"BadArray", "[2]any"}, {"Callback", "func(string)"},
	} {
		m := newManifest("host", packageBindings{Path: pkg.Path(), Names: []string{test.name}})
		_, err := m.generateBindings(xgofront.Packages{pkg.Path(): pkg}, nil)
		if err == nil || !strings.Contains(err.Error(), pkg.Path()+"."+test.name) || !strings.Contains(err.Error(), test.part) {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

func TestFunctionSelection(t *testing.T) {
	const path = "fixture/api"
	imports := xgofront.Packages{
		"os": checkPackage(t, "os", `package os; func Exit(int)`, nil),
		path: checkPackage(t, path, `package api
 func Score(int) int
 func Balance() int
 func Label() string
 func Reset()
 func Visit(func())
 `, nil),
	}
	var diag strings.Builder
	m, err := discoverManifest("host", imports, []string{"os", path}, nil, false, &diag)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Bindings) != 1 || m.Bindings[0].Path != path || !strings.Contains(diag.String(), "os.Exit: already provided") {
		t.Fatalf("discovery %+v, %s", m, diag.String())
	}
	m.Bindings[0].Names = []string{"Score", "Balance", "Label"}
	m.Bindings[0].Effects = map[string]string{"Score": "pure", "Balance": "readonly", "Label": "readonly"}
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "GoFunc: api.Score, Effect: ixgo2.EffectPure, Direct: true",
		"GoFunc: api.Balance, Effect: ixgo2.EffectReadOnly, Direct: true",
		"GoFunc: api.Label, Effect: ixgo2.EffectReadOnly, Invoke:")
	rejectSource(t, string(src), "Reset")
	for _, g := range []packageBindings{
		{Path: "os", Names: []string{"Exit"}},
		{Path: path, Names: []string{"Score", "Score"}},
		{Path: path, Names: []string{"Score"}, Effects: map[string]string{"Score": "unsafe"}},
		{Path: path, Names: []string{"Visit"}, Effects: map[string]string{"Visit": "pure"}},
	} {
		m.Bindings = []packageBindings{g}
		if _, err := m.generateBindings(imports, nil); err == nil {
			t.Errorf("accepted %+v", g)
		}
	}
}

func TestExtensionPlan(t *testing.T) {
	const path = "fixture/api"
	pkg := checkPackage(t, path, `package api
var Count int
var Closed error
const Rate = 1.5
func Apply(int, func(int)) int
func Nested(func(func()))
type Account struct{}
func (*Account) Total() int`, nil)
	exports := packageExports(path, nil)
	exports.Importer = xgofront.Packages{path: pkg}
	root := fstest.MapFS{
		"_script/extra.go": {Data: []byte("package api; func Wrap() int { return Get() }")},
		"adapters.go": {Data: []byte(`package host
import ix "github.com/joeykchen/ixgo2/runtime"
var Get = ix.HostFunc[func() int](invoke)`)},
	}
	m := newManifest("host")
	for _, name := range []string{"Count", "Nested"} {
		err := m.planExtension(exports, path, root, []string{name}, false)
		if err == nil || !strings.Contains(err.Error(), path+"."+name+":") || len(m.Bindings) != 0 {
			t.Fatalf("explicit %s: %v, bindings %+v", name, err, m.Bindings)
		}
	}
	if err := m.planExtension(exports, path, root, nil, false); err != nil {
		t.Fatal(err)
	}
	clear(root) // Emission must use the files selected during planning.
	group := m.Bindings[0]
	if strings.Join(group.Names, ",") != "Apply,Closed" || strings.Join(group.Literals, ",") != "Rate" || len(group.Objects) != 1 {
		t.Fatalf("unexpected selection %+v", group)
	}
	generate := func() string {
		t.Helper()
		data, err := newGenerator().generateBindings(m, exports.Index, root)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	got := generate()
	wantSource(t, got, "func Wrap() int", "fixture/api.Get", "var Closed error", "func Apply(int, func(int)) int", "func (*Account) Total() int", "XgoNewAccount")
	rejectSource(t, got, "Count", "Nested")
	if got != generate() {
		t.Fatal("emitting the same plan twice changed the result")
	}
	if len(m.extension.files["adapters.go"].Tree.Imports) != 1 {
		t.Fatal("adapter signature checks modified the cached syntax")
	}
}

func TestGeneratedConstants(t *testing.T) {
	const path = "fixture/tools"
	pkg := checkPackage(t, path, `package tools
 const Caption = "item\n"
 const Valid bool = true
 const Max uint64 = 1<<64 - 1
 const Rate = 7
 const Fraction = 0.25
 type Count int
 const One Count = 1
 `, nil)
	g := newGenerator()
	for _, name := range []string{"Caption", "Valid", "Max", "Rate"} {
		if err := g.emitSymbol(pkg.Scope().Lookup(name), nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Fraction", "One"} {
		if err := g.emitSymbol(pkg.Scope().Lookup(name), nil); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	hosts := ixgo2.Bindings{path: ixgo2.SourcePackage{"package.go": g.stubs[path].String()}}
	p := ixgotest.Compile(t, `import "fixture/tools"
func Run() bool {
 var m uint64 = tools.Max
 var n int8 = 6 * tools.Rate
 return m == ^uint64(0) && tools.Valid && n == 42 && tools.Caption == "item\n"
}`, hosts)
	if !ixgotest.Run(t, p, "Run").Bool() {
		t.Fatal("Run() returned false")
	}
}

func TestDirectSignature(t *testing.T) {
	if directAdapter(slices.Repeat([]string{"int"}, 129), nil, false) {
		t.Fatal("oversized signature accepted")
	}
	pkg := checkPackage(t, "example.com/pair", `package pair
 type Index int
 type Alias = int
 func Tick()
 func Sample()float64
 func Reduce(Alias)int
 func Split(int)(int,int)
 func Div(float64,float64)float64
 func Less(float64,int)bool
 func Clamp(int,int,int)int
 func CompareBytes([]byte,[]byte) int
 func EqualBytes([]uint8,[]byte) bool
 func IndexByte(string,byte)int
 func Parse(string)(int,error)
 func Cut(string,string)(string,string,bool)
 func Join([]string,string)string
 func Parts(string,string)[]string
 func Concat(...string)string
 func Max(...int)int
 func Slice([]string)string
 func Boxed(...any)string
 func Aliased(interface{},Alias)any
 func At(any,int)any
 func AtInt(any,int)int
 func AtFloat(any,int)float64
 func Equal(any,any)bool
 func Compare(any,any)int
 func Append(any,any)any
 func Rand(any,any)float64
 func RandInt(int,int)float64
 func CompareFloat(float64,float64)int
 func EqualFloat(float64,float64)bool
 func Set(any,int,any)
 func SetInt(any,int,int)
 func MatchInt(any,int,int)bool
 func MatchFloat(any,int,float64)bool
 func MatchAny(any,int,any)bool
 func ContainsAt(any,any,int)bool
 func Named(any,Index)any
 func NamedInput(Index)int
 func NamedOutput()Index
 func NamedReturn(int)Index
 func Unary(any)int
 func Variadic(any,...int)any
 func Pair(any,int)(int,int)
 func Four(int,int,int,int)int
 func Triple(int)(int,int,int)
 `, nil)
	for _, name := range pkg.Scope().Names() {
		fn, ok := pkg.Scope().Lookup(name).(*types.Func)
		if !ok {
			continue
		}
		want := !slices.Contains([]string{"Unary", "Variadic", "Pair", "Four", "Triple", "Slice", "Boxed"}, name)
		for _, effect := range []string{"", "Effect: ixgo2.EffectPure, "} {
			g := new(generator)
			err := g.emitFunction(fn.Signature(), name, "pair."+name, functionOptions{metadata: effect})
			if strings.HasPrefix(name, "Named") {
				if err == nil {
					t.Errorf("%s: accepted a defined type as a builtin", name)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			direct := strings.TrimSpace(g.calls.String()) == `"`+name+`": pair.`+name+","
			if direct != (effect == "" && want) || !strings.Contains(g.calls.String(), effect) {
				t.Fatalf("%s: %s", name, g.calls.String())
			}
		}
	}
	// Direct binding must not bypass the validation of native_args.
	fn := pkg.Scope().Lookup("Div").(*types.Func)
	err := new(generator).emitFunction(fn.Signature(), "Div", "pair.Div", functionOptions{native: true})
	if err == nil || !strings.Contains(err.Error(), "native_args") {
		t.Errorf("native_args on Div: got %v, want rejection", err)
	}
}

func TestSharedAdapters(t *testing.T) {
	const path = "example.org/text"
	pkg := checkPackage(t, path, `package text
	type Char = rune
	func Alpha(rune) bool
	func Digit(Char) bool
	func Space(int32) bool
	func Punct(rune) bool
	func Count([]rune) int
	`, nil)
	g := newGenerator()
	m := newManifest("host", packageBindings{
		Path: path, Names: []string{"Alpha", "Digit", "Space", "Punct", "Count"},
		Effects: map[string]string{"Punct": "pure"},
	})
	src, err := g.generateBindings(m, testIndex(xgofront.Packages{path: pkg}), nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "ixgenBind0(text.Alpha)", "ixgenBind0(text.Digit)", "ixgenBind0(text.Space)",
		"func ixgenBind0(fn func(rune) bool)", "GoFunc: text.Punct, Effect: ixgo2.EffectPure", "GoFunc: text.Count")
	// An overlay must still remove individual entries in the shared table.
	g.image.Hosts = map[string]bool{path + ".Digit": true}
	trimmed, err := g.finishBindings(bytes.NewBuffer(src))
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(trimmed), "ixgenBind0(text.Digit)")
	rejectSource(t, string(trimmed), "text.Alpha", "text.Space", "text.Punct", "text.Count")
}

func TestTrimClassCommands(t *testing.T) {
	g := newGenerator()
	g.image.Hosts = map[string]bool{"keep": true}
	src := bytes.NewBufferString(`package host
	var calls = ixgo2.Bindings{
		"drop": ixgo2.BindCommand(resolve, (*book.Book).Clear),
		"drop2": ixgo2.BindCommand2(resolve, (*book.Book).Move),
		"drop3": ixgo2.BindCommand3(resolve, (*book.Book).Scale),
		"drop4": ixgo2.BindCommandAny(resolve, (*book.Book).Send),
		"drop5": ixgo2.BindCommandAnyArg(resolve, (*book.Book).SendTo),
		"drop6": ixgo2.BindCommandArgAny(resolve, (*book.Book).Select),
		"drop7": ixgo2.BindCommand2Any(resolve, (*book.Book).Copy),
		"drop8": ixgo2.BindGetter(resolve, (*book.Book).Size),
		"drop9": ixgo2.BindQuery(resolve, (*book.Book).Count),
		"keep": ixgo2.BindCommandArg(resolve, (*book.Book).Label),
	}`)
	trimmed, err := g.finishBindings(src)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(trimmed), "ixgo2.BindCommandArg(resolve, (*book.Book).Label)")
	rejectSource(t, string(trimmed), "drop")
}

func TestNativeArguments(t *testing.T) {
	const path = "example/codec"
	pkg := checkPackage(t, path, `package value
		func Encode(any)([]byte,error)
		func Decode([]byte,any)error
		func Scan(string,...any)(int,error)
		func Write(any,...int)error
		func Read([]any)error
		func Wrong(int)error
		func Both(any,any)error
		func Callback(any,func())error
		func Missing(any)int
	`, nil)
	generate := func(names, native []string, effects map[string]string) ([]byte, error) {
		m := newManifest("host", packageBindings{Path: path, Names: names, NativeArgs: native, Effects: effects})
		return m.generateBindings(xgofront.Packages{path: pkg}, nil)
	}
	names := []string{"Encode", "Decode", "Scan", "Write", "Read"}
	src, err := generate(names, names, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(src), "f.WithNative(0,", "f.WithNative(1,", "f.WithNativeArgs(1,", "value.Encode(c)", "value.Scan(f.String(0), c...)",
		"value.Write(c, ixgo2.HostSlice[int](f, 1)...)", "value.Read(c)")
	for _, name := range []string{"Wrong", "Both", "Callback", "Missing"} {
		if _, err := generate([]string{name}, []string{name}, nil); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := generate(names, []string{"Wrong"}, nil); err == nil {
		t.Fatal("accepted an unlisted native argument")
	}
	if _, err := generate(names, names, map[string]string{"Encode": "pure"}); err == nil {
		t.Fatal("accepted a pure function with writeback")
	}
}
