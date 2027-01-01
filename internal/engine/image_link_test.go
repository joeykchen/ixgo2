package engine

import (
	"context"
	"errors"
	"go/token"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestImageEmptyHostSymbols(t *testing.T) {
	img, err := Snapshot(newProgram(Code{Files: token.NewFileSet(), Symbols: NewHostSymbols(0, 0)}), false)
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Symbols; s == nil || s.ReflectionOnly || s.Declarations != nil || s.Aliases != nil || s.Views != nil || s.Receivers != nil {
		t.Fatalf("empty host symbols = %+v", s)
	}
}

func TestImageMethodListPrefix(t *testing.T) {
	a := &Function{Name: "A", FunctionCode: FunctionCode{MethodWrap: true}}
	b := &Function{Name: "B", FunctionCode: FunctionCode{MethodWrap: true, Captures: []Capture{{}}, SignatureID: 2}}
	body := &Function{Name: "B", FunctionCode: FunctionCode{SignatureID: 3}}
	p := newProgram(Code{Funcs: []*Function{a, b, body}, Symbols: NewHostSymbols(0, 0)})
	desc := ImageDynamic{ID: 1, Kind: Integer, Listed: []bytecode.MethodWrapper{{Function: 0, Identity: "T.A"}}}
	recv, err := desc.Restore(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	recv.View = &reflectx.ScriptType{ReflectKind: reflect.Int}
	signature := func(id int) *DynamicType {
		return &DynamicType{ID: id, Kind: Callable, ReflectInfo: &ReflectInfo{View: &reflectx.ScriptType{ReflectKind: reflect.Func}}}
	}
	link := imageLinker{p: p, types: map[int]*DynamicType{1: recv, 2: signature(2), 3: signature(3)}}
	adapter := imageReflection{Methods: []imageReflectedMethod{{
		Name: "B", Identity: "T.B", Signature: 2, Expression: 3, Wrapper: 2, Target: 3,
	}}}
	img := imageSymbols{Views: []ImageView{{ID: 1, Adapter: &adapter}}}
	if err := img.linkAdapters(&link); err != nil {
		t.Fatal(err)
	}
	if got := recv.Listed; len(got) != 2 || got[0].Wrapper != a || got[1].Wrapper != b || got[1].Target != body {
		t.Fatalf("linked methods = %+v", got)
	}
	if ids := p.code.Symbols.Methods; ids[a] != "T.A" || ids[b] != "T.B" {
		t.Fatalf("method identities = %v", ids)
	}
}

func TestImageDeferredFieldViews(t *testing.T) {
	empty := &reflectx.ScriptType{ReflectKind: reflect.Struct, Fields: []reflectx.Field{}}
	root := &reflectx.ScriptType{ReflectKind: reflect.Struct}
	child := &reflectx.ScriptType{ReflectKind: reflect.Struct, Fields: []reflectx.Field{{View: empty}, {View: root}}}
	root.Fields = []reflectx.Field{{View: PointerViewOf(child)}}

	w := symbolWriter{imageSymbols: &imageSymbols{}, index: make(map[Type]int)}
	id := w.saveView(root)
	// The first pass through child encounters root after saving empty.
	if id != 2 || len(w.Views) != 4 || w.Views[0].Fields != nil || w.Views[1].Element != 4 ||
		!reflect.DeepEqual(w.Views[id].Fields, []imageField{{Type: 1}}) ||
		!reflect.DeepEqual(w.Views[3].Fields, []imageField{{Type: 0}, {Type: id}}) {
		t.Fatalf("root %d, views %+v", id, w.Views)
	}
}

func TestImageConstantDecoder(t *testing.T) {
	// A missing decoder must fail at link time, even if the host would
	// never query the declaration. A full decoder rejects the empty value.
	link := imageLinker{p: newProgram(Code{Symbols: NewHostSymbols(1, 0)})}
	img := imageSymbols{Declarations: []imageDecl{{Key: "N", Symbol: Symbol{Kind: token.CONST}}}}
	// External tests in this binary link the compiler and both libraries.
	saved := decodeConstant.Swap(nil)
	defer decodeConstant.Store(saved)
	if err := img.restore(&link); err == nil || !strings.Contains(err.Error(), "runtime/exactconst") {
		t.Fatalf("missing decoder: %v", err)
	}
	EnableExactConstants()
	if err := img.restore(&link); err == nil || !strings.Contains(err.Error(), "invalid components") {
		t.Fatalf("empty constant: %v", err)
	}
}

func TestImageGlobalResultSites(t *testing.T) {
	globals := map[string]Variable{"alias": {15, Integer}, "other": {15, Text}, "text": {17, Text}}
	var sites []imageSite
	for n := range 16 {
		globals[string(rune('a'+n))] = Variable{Reg(n), Integer}
		sites = append(sites, imageSite{Index: n})
	}
	load := func(sites []imageSite) error {
		link := imageLinker{
			p:        newProgram(Code{GlobalCount: 18, Globals: globals}),
			bindings: Bindings{"time.Weekday": reflect.TypeFor[time.Weekday]()},
			types:    make(map[int]*DynamicType),
		}
		return link.linkExports([]imageExport{{
			Path: "time", Name: "Weekday", Type: &ImageDynamic{ID: 1, Kind: Integer}, Sites: sites,
		}}, LoadOptions{})
	}
	if err := load(sites); err != nil {
		t.Fatal(err)
	}
	// Negative, duplicate, unnamed, mismatched kind, out of range and truncated.
	for _, index := range []int{-1, 0, 16, 17, 18, 1 << 16} {
		if err := load(append(sites, imageSite{Index: index})); err == nil {
			t.Fatalf("accepted global index %d", index)
		}
	}
}

func TestSparseGlobalResultSites(t *testing.T) {
	globals := map[string]Variable{"last": {65535, Integer}}
	sites := resultSites{p: newProgram(Code{Globals: globals, GlobalCount: 1 << 16})}
	for range 10 {
		if _, ok := sites.target(imageSite{Index: 65535}, Integer); !ok {
			t.Fatal("missing high slot")
		}
	}
	if sites.kinds != nil {
		t.Fatal("allocated a dense index for one named slot")
	}
}

func TestImageMemoAvailability(t *testing.T) {
	if MemoEnabled {
		t.Skip("only applies to builds without memoization")
	}
	img := ProgramImage{Functions: []FunctionImage{{}}}
	p := newProgram(Code{Funcs: []*Function{{}}})
	if err := img.restoreMemo(p); err != nil {
		t.Fatal(err)
	}
	img.Functions[0].Memo = true
	if err := img.restoreMemo(p); err != ErrMemoDisabled {
		t.Fatalf("memoized image: %v", err)
	}
}

func TestImageAdapterMetadata(t *testing.T) {
	layout := methodLayout{Name: "pkg.(*Number).Add", Pointer: true, Receiver: Integer, Params: []Kind{Integer}, Result: Integer}
	body := &Function{FunctionCode: FunctionCode{Params: []Kind{PointerKind, Integer}, Results: []Kind{Integer}}}
	adapter := DirectMethod(func(MethodCall) Value { return Int(0) })
	hosts := Bindings{layout.Name: adapter}
	p := newProgram(Code{Funcs: []*Function{body}})
	desc := func(m methodLayout) *ImageDynamic {
		return &ImageDynamic{ID: 1, Kind: PointerKind, Methods: []imageMethod{{ID: "Add", Signature: 1, Function: 1, Adapter: &m}}}
	}
	if _, err := desc(layout).Restore(p, hosts); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []func(*methodLayout){
		func(m *methodLayout) { m.Name = "pkg..Add" },
		func(m *methodLayout) { m.Name = "pkg.Number.Add" },
		func(m *methodLayout) { m.Name = "pkg.(*Number).Sub" },
		func(m *methodLayout) { m.Pointer = false },
		func(m *methodLayout) { m.Receiver = PointerKind },
		func(m *methodLayout) { m.Fields = []Kind{Integer} },
		func(m *methodLayout) { m.Result = Callable },
		func(m *methodLayout) { m.Result = Void },
		func(m *methodLayout) { m.Params = nil },
		func(m *methodLayout) { m.Params = []Kind{recordSlice} },
		func(m *methodLayout) { m.Params = []Kind{Text} },
	} {
		bad := layout
		corrupt(&bad)
		if _, err := desc(bad).Restore(p, Bindings{bad.Name: adapter}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestImagePromotedMethodPair(t *testing.T) {
	body := Function{Name: "<Read>", FunctionCode: FunctionCode{MethodWrap: true, Params: []Kind{PointerKind}, Results: []Kind{Integer}}}
	adapter := body
	other := body
	other.Params = []Kind{Structure}
	p := newProgram(Code{Funcs: []*Function{&body, &adapter, &other}})
	base := imageMethod{ID: "Read", Signature: 1, Function: 1}
	call := imageMethod{ID: "Read", Signature: 1, Function: 2, Direct: true}
	bad := call
	bad.Function = 3
	desc := ImageDynamic{ID: 1, Kind: PointerKind, Methods: []imageMethod{base, call}}
	if _, err := desc.Restore(p, nil); err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]imageMethod{{call}, {base, bad}, {base, call, call}, {base, call, base}} {
		desc.Methods = items
		if _, err := desc.Restore(p, nil); err == nil {
			t.Fatal("accepted inconsistent promoted method pair")
		}
	}
}

func TestImageDirectValidation(t *testing.T) {
	f := &Function{FunctionCode: FunctionCode{Size: 3, Params: []Kind{PointerKind}, Results: []Kind{Integer}, Code: []Instruction{{Op: OpDirectCall, D: 1, A: 2}}}}
	layout := functionLayout{
		Origin: HostOrigin{Name: "Read", External: true},
		Params: []DirectParam{{Kind: Structure, Fields: []Kind{Integer}, Pointer: true}},
		Result: DirectParam{Kind: Integer},
	}
	if !layout.valid(f, 2) || layout.valid(f, 1) {
		t.Fatal("invalid direct wrapper register")
	}
	for _, arg := range []DirectParam{
		{Kind: Structure, Fields: []Kind{Integer}},
		{Kind: Structure, Fields: []Kind{ReferenceSlice}, Pointer: true},
		{Kind: Integer, Pointer: true},
		{Kind: PointerKind},
		{Kind: Void},
	} {
		layout.Params[0] = arg
		if layout.valid(f, 2) {
			t.Fatalf("accepted %+v", arg)
		}
	}
}

func TestImageLibraryValidation(t *testing.T) {
	timer := HostOrigin{Name: "time.timer", Private: true, Signature: libraryAdapters["time"]["timer"].Signature}
	s := HostCallPlan{HostCall: HostCall{Origin: timer, X: 1}}
	if _, err := s.Link(nil); err != nil {
		t.Fatal(err)
	}
	if !s.Valid(3, 1) || s.Valid(2, 1) {
		t.Fatal("wrong timer result window")
	}
	s.X = 3
	if s.Valid(3, 1) {
		t.Fatal("invalid timer argument accepted")
	}
	now := HostOrigin{Name: "time.now", Private: true, Signature: libraryAdapters["time"]["now"].Signature}
	for _, mutate := range []func(*HostCallPlan){
		func(c *HostCallPlan) { c.Origin.Name = "time.unknown" },
		func(c *HostCallPlan) { c.Origin.Linked = true },
		func(c *HostCallPlan) { c.Origin.External = true },
		func(c *HostCallPlan) { c.Origin.Signature = "func()" },
		func(c *HostCallPlan) { c.X = 1 },
		func(c *HostCallPlan) { c.Boxed = &BoxedCallPlan{} },
	} {
		bad := HostCallPlan{HostCall: HostCall{Origin: now}}
		mutate(&bad)
		if _, err := bad.Link(Bindings{bad.Origin.Name: func() {}}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	var v int
	if _, err := timer.address(Bindings{"time.timer": &v}); err == nil {
		t.Fatal("private adapter used as address")
	}
}

func TestImageErrorIdentity(t *testing.T) {
	for _, e := range []error{io.EOF, context.Canceled, context.DeadlineExceeded} {
		name, err := imageErrorName(e)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := imageErrorTarget(name); err != nil || got != e {
			t.Fatal(name, got, err)
		}
	}
	if _, err := imageErrorName(errors.New("EOF")); err == nil {
		t.Fatal("unregistered error")
	}
	if _, err := imageErrorTarget("io.Reader"); err == nil {
		t.Fatal("invalid library error")
	}
}

func TestImageQueryProvenance(t *testing.T) {
	var f Function
	f.Code = []Instruction{{Op: OpNativeQuery}, {Op: OpSelect, A: DynamicSelectMode}}
	f.Literals = []Literal{{}}
	for name, q := range NativeQueries() {
		f.Literals[0].Val.X = q.Run
		if !f.validImageQuery(0) || f.IsSelectQuery() != q.Selects {
			t.Errorf("lost query %s", name)
		}
		// The same name and function value do not make a registered handle.
		copied := *q.Run.queryEntry
		other := NativeQuery{&copied}
		f.Literals[0].Val.X = other
		if _, err := QueryName(other); err == nil || f.validImageQuery(0) || f.IsSelectQuery() {
			t.Errorf("unregistered query for %s", name)
		}
	}
}

func TestImageInvalidStream(t *testing.T) {
	p := new(Program)
	f := &Function{Module: p, Name: "<native.Read>", FunctionCode: FunctionCode{Params: []Kind{InterfaceKind, ByteSlice}, Results: []Kind{Integer, ErrorKind}}}
	for _, args := range [][]bytecode.StreamArg{
		{{Arg: 1, Method: "Missing"}}, {{Arg: 0, Method: "Read"}}, {{Arg: 3, Method: "Read"}}, {{Arg: 2, Method: "Read"}}, {{Arg: 1, Method: "Read"}, {Arg: 1, Method: "Write"}},
	} {
		v := FunctionImage{Streams: args}
		if v.RestoreInputs(f) == nil {
			t.Fatal(args)
		}
	}
	for _, name := range []string{"io.Reader.Write", "io.Writer.Write", "io.Reader.ReadByte"} {
		if run, _ := f.QueryTarget(name); run.Valid() {
			t.Fatal(name)
		}
	}
}

func TestImageInputWindows(t *testing.T) {
	img := ProgramImage{Functions: []FunctionImage{
		{Params: []Kind{Callable, PointerKind, InterfaceKind, Integer}, Signatures: []int{9, 3, 0, 0, 0},
			Pointers: []bytecode.PointerArg[Kind]{{Arg: 2, Elem: Integer}},
			Streams:  []bytecode.StreamArg{{Arg: 3, Method: "Read"}}},
		{Params: []Kind{Integer, Callable}, Signatures: []int{0, 0, 7}},
		{Params: []Kind{Integer}, Signatures: []int{8, 0}},
		{Params: []Kind{Integer}},
	}}
	for j := range img.Functions {
		f := &img.Functions[j]
		f.Size = len(f.Params)
		f.Code = []Instruction{{Op: OpReturn}, {Op: OpUnwind}}
		f.Locations = make([]token.Pos, len(f.Code))
	}
	p := newProgram(Code{Funcs: make([]*Function, len(img.Functions))})
	if err := img.initFunctions(p); err != nil {
		t.Fatal(err)
	}
	for j, n := range []int{3, 2, 0, 0} {
		f := p.code.Funcs[j]
		if err := img.Functions[j].RestoreInputs(f); err != nil || len(f.inputs) != n || cap(f.inputs) != n {
			t.Fatal(j, f.inputs, err)
		}
	}
	s := snapshot{program: p}
	if err := s.Append(p.code.Funcs); err != nil {
		t.Fatal(err)
	}
	for j, f := range s.Functions {
		if cap(f.Signatures) != len(f.Signatures) || !reflect.DeepEqual(f.Signatures, img.Functions[j].Signatures) {
			t.Fatal(j, f.Signatures)
		}
	}
}

func TestImageAdjacentHostCalls(t *testing.T) {
	o := HostOrigin{Name: "sub", Signature: "func(int, int) int", External: true}
	linked := o
	linked.Linked = true
	for _, offset := range []int{0, 10} {
		pair := LinkBinding{
			Default: func(x, y int) int { return offset + x - y },
			Target:  func(x, y int) int { return offset + x + y },
		}
		var f Function
		f.CallPlans = []HostCallPlan{
			{HostCall: HostCall{Origin: o, X: 0, Y: 1}},
			{HostCall: HostCall{Origin: o, X: 1, Y: 0}},
			{HostCall: HostCall{Origin: linked, X: 1, Y: 0}},
			{HostCall: HostCall{Origin: o, X: 0, Y: 1}},
		}
		f.Calls = make([]NativeCall, len(f.CallPlans))
		if err := (&FunctionImage{}).restore(&f, &imageLinker{bindings: Bindings{o.Name: pair}}); err != nil {
			t.Fatal(err)
		}
		r := []Slot{{I: 7}, {I: 2}, {}}
		for i, want := range []int{5, -5, 9, 5} {
			p, c := f.CallPlans[i], f.Calls[i]
			c.Invoke(r, 2, c.X, c.Y)
			if p.In != 2 || p.Out != 1 || r[2].I != offset+want {
				t.Errorf("site %d: layout %d/%d, result %d, want %d", i, p.In, p.Out, r[2].I, offset+want)
			}
		}
	}
}

func TestImageAdjacentBoxedCalls(t *testing.T) {
	o := HostOrigin{Name: "first", Signature: "func(...any) string", External: true}
	link := imageLinker{bindings: Bindings{o.Name: func(args ...any) string { return args[0].(string) }}}
	var f Function
	f.Calls = make([]NativeCall, 2)
	f.CallPlans = make([]HostCallPlan, 2)
	for i := range f.CallPlans {
		f.CallPlans[i].Origin = o
		f.CallPlans[i].Boxed = &BoxedCallPlan{Args: []Variable{{Index: Reg(i), Kind: Text}}}
	}
	var img FunctionImage
	if err := img.restore(&f, &link); err != nil {
		t.Fatal(err)
	}
	r := []Slot{vm.Str("one"), vm.Str("two"), {}}
	for i, c := range f.Calls {
		c.Invoke(r, 2, c.X, c.Y)
		if r[2].Text() != r[i].Text() {
			t.Errorf("site %d: got %q, want %q", i, r[2].Text(), r[i].Text())
		}
	}
	f.CallPlans[1].Boxed.Fixed = 1
	if err := img.restore(&f, &link); err == nil {
		t.Fatal("accepted invalid arity at the second site")
	}
	f.CallPlans[1].Boxed.Fixed = 0
	f.CallPlans[1].Origin.Signature = "func() string"
	if err := img.restore(&f, &link); err == nil {
		t.Fatal("accepted a different signature at the second site")
	}
}

func TestImageBoxedWindows(t *testing.T) {
	c := &BoxedCallPlan{Args: []Variable{{Index: 1, Kind: Text}}, Fixed: 1, Spread: true, Tail: 2}
	printf := HostOrigin{Name: "fmt.Printf", Signature: "func(string, ...any) (int, error)"}
	s := HostCallPlan{HostCall: HostCall{Origin: printf, Boxed: c}}
	if _, err := s.Link(nil); err != nil {
		t.Fatal(err)
	}
	if !s.Valid(3, 1) || s.Valid(3, 2) || s.Valid(2, 0) {
		t.Fatal("unexpected result or tail window")
	}
	c.Args[0].Index = 3
	if s.Valid(3, 0) {
		t.Fatal("out-of-range argument")
	}
	c.Fixed = 0
	if _, err := s.Link(nil); err == nil {
		t.Fatal("accepted incorrect fixed arity")
	}
}

func TestImageVariadicElementIdentity(t *testing.T) {
	intPtr := reflect.TypeFor[*int]()
	tail := &DynamicType{Kind: ReferenceSlice, ReflectInfo: &ReflectInfo{View: SliceViewOf(intPtr)}}
	elem := &DynamicType{Kind: PointerKind, ReflectInfo: &ReflectInfo{View: intPtr}}
	if !tail.variadicSliceOf(elem) {
		t.Fatal("valid pointer tail rejected")
	}
	elem.View = reflect.TypeFor[*string]()
	if tail.variadicSliceOf(elem) {
		t.Fatal("accepted unrelated pointer")
	}
	elem.Kind, elem.View = Integer, intPtr
	if tail.variadicSliceOf(elem) {
		t.Fatal("accepted wrong storage")
	}
}

func TestImageRejectsInvalidViewCycles(t *testing.T) {
	for _, view := range []ImageView{
		{Kind: reflect.Struct, Fields: []imageField{{Type: 0}}},
		{Kind: reflect.Pointer, Indirect: true, Element: 1},
		{Kind: reflect.Slice, Native: true, Element: 1},
	} {
		var link imageLinker
		if err := link.restoreViews([]ImageView{view}); err == nil {
			t.Errorf("accepted invalid %s cycle", view.Kind)
		}
	}
}

func TestImageViewRestoreHelpers(t *testing.T) {
	views := []Type{reflect.TypeFor[int]()}
	view := ImageView{Element: 1, Kind: reflect.Pointer, Indirect: true}
	elem, err := view.element(views)
	if err != nil || elem != views[0] {
		t.Fatalf("element = %v, %v", elem, err)
	}
	if _, err := (ImageView{Element: 2}).element(views); err == nil {
		t.Fatal("invalid element accepted")
	}
	if err := (ImageView{Kind: reflect.Chan, Native: false, ChanDir: reflect.BothDir}).validateMetadata(); err == nil {
		t.Fatal("unexpected channel metadata accepted")
	}
}

// A nested field may lack its own storage descriptor.
func TestImageChannelField(t *testing.T) {
	for _, tc := range []struct {
		dir     reflect.ChanDir
		display string
		want    reflect.Type
	}{
		{reflect.SendDir, "<-chan int", reflect.TypeFor[chan<- int]()},
		{reflect.RecvDir, "", reflect.TypeFor[<-chan int]()},
		{reflect.BothDir, "", reflect.TypeFor[chan int]()},
		{0, "<-chan int", nil},
		{4, "chan int", nil},
	} {
		field := ImageView{Kind: reflect.Chan, Native: true, Element: 1, Display: tc.display, ChanDir: tc.dir}
		var link imageLinker
		err := link.restoreViews([]ImageView{{Native: true, Kind: reflect.Int}, field})
		if (err != nil) != (tc.want == nil) || err == nil && link.views[1] != tc.want {
			t.Errorf("direction %v, display %q: got %v, %v, want %v", tc.dir, tc.display, link.views, err, tc.want)
		}
	}
}

func TestImageSharedDescriptorIdentity(t *testing.T) {
	desc := &ImageDynamic{ID: 1, Kind: Integer}
	symbols := imageSymbols{ReflectionOnly: true, Receivers: []*ImageDynamic{desc}}
	link := imageLinker{p: new(Program), types: make(map[int]*DynamicType)}
	if err := symbols.restore(&link); err != nil {
		t.Fatal(err)
	}
	f := &Function{Module: link.p, FunctionCode: FunctionCode{Size: 1}}
	var got Literal
	for _, x := range []ImageLiteral{{Bound: desc.ID}, {Dynamic: desc}} {
		if err := x.restore(f, &got, &link); err != nil {
			t.Fatal(err)
		}
		if (got.Val.X == link.types[desc.ID]) != (x.Bound != 0) {
			t.Fatal("lost distinction between shared and inline descriptors")
		}
	}
	if err := symbols.restore(&link); err == nil {
		t.Fatal("accepted duplicate type ID")
	}
	missing := ImageLiteral{Bound: desc.ID + 1}
	if err := missing.restore(f, &got, &link); err == nil {
		t.Fatal("accepted unknown type ID")
	}
}
