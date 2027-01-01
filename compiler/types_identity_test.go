package compiler

import (
	"fmt"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/typekey"
)

func TestContainerSignatureIdentity(t *testing.T) {
	integer := types.Typ[types.Int]
	alias := types.NewAlias(types.NewTypeName(0, nil, "Alias", nil), integer)
	nested := func(x types.Type, dir types.ChanDir) types.Type {
		return types.NewMap(x, types.NewChan(dir, types.NewSlice(types.NewPointer(types.NewArray(x, 3)))))
	}
	const want = "map[int]chan2 []*[3]int"
	for _, elem := range []types.Type{integer, alias} {
		if got := typekey.Of(nested(elem, types.RecvOnly)); got != want {
			t.Errorf("signature %q, want %q", got, want)
		}
		if typekey.Of(nested(elem, types.SendOnly)) == want {
			t.Error("channel direction was lost")
		}
	}
}

func TestInterfaceMethodOrder(t *testing.T) {
	// Model a method with its own type parameter, independent of source syntax.
	param := types.NewTypeParam(types.NewTypeName(0, nil, "T", nil), types.Universe.Lookup("any").Type())
	sig := types.NewSignatureType(nil, nil, []*types.TypeParam{param}, nil, nil, false)
	generic := types.NewFunc(0, nil, "Generic", sig)
	only := types.NewInterfaceType([]*types.Func{generic}, nil).Complete()
	pkg := types.NewPackage("p", "p")
	hidden := types.NewFunc(0, pkg, "alpha", types.NewSignatureType(nil, nil, nil, nil, nil, false))
	params := types.NewTuple(types.NewVar(0, pkg, "n", types.Typ[types.Int]))
	exported := types.NewFunc(0, pkg, "Écho", types.NewSignatureType(nil, nil, nil, params, nil, false))
	mixed := types.NewInterfaceType([]*types.Func{exported, hidden}, []types.Type{only}).Complete()

	c := compiler{compilation: new(compilation)}
	c.p = new(engine.Code)
	c.localTypes = make(map[*types.TypeName]localType)
	c.reflection.methods = true
	if d := c.descriptor(0, only); d.Methods != nil || d.Listed != nil {
		t.Fatal("filtered methods created a runtime method table")
	}
	d := c.descriptor(0, mixed)
	// Dispatch assigns signature IDs in "p.alpha", "Écho" order.
	if len(d.Methods) != 2 || c.methodKey(hidden).Signature >= c.methodKey(exported).Signature {
		t.Fatalf("dispatch keys %v", d.Methods)
	}
	if len(d.Listed) != 2 || d.Listed[0].Name != "Écho" || d.Listed[1].Name != "alpha" {
		t.Fatalf("reflected methods %v", d.Listed)
	}
}

func TestRecursiveReflectedSignatures(t *testing.T) {
	const src = `import "reflect"
	type Node struct{ Next *Node }
	type Alias = Node
	type Link = func(node Alias, tail ...Alias) (Alias, int)
	type Identity = func(Alias) Alias
	func run() bool {
		n := reflect.TypeOf(Node{})
		if n.Field(0).Type.Elem() != n { return false }
		var f Link
		var g Identity
		t := reflect.TypeOf(f)
		return t.In(0) == n && t.In(1).Elem() == n && t.Out(0) == n &&
			t.String() == "func(main.Node, ...main.Node) (main.Node, int)" &&
			reflect.TypeOf(g).String() == "func(main.Node) main.Node"
	}`
	for _, p := range statePrograms(t, src) {
		if v, err := invokeGoParity(bindProgram(t, p)("run"), 1); err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}

// Equivalent spellings share one reflected type. Neither encounter order
// nor a bytecode round trip should change its display name.
func TestReflectedAliasOrder(t *testing.T) {
	const src = `import (
		"fmt"
		"reflect"
	)
	type N int
	type B = N
	type A = int
	type Pair[X, Y any] struct{}
	func run() string {
		var x %s
		var y %s
		a, b := reflect.TypeOf(x), reflect.TypeOf(y)
		if a != b { return "different type identities" }
		if got := fmt.Sprintf("%%T", x); got != a.String() { return "inconsistent formatting: " + got }
		return a.String()
	}`
	for _, tc := range []struct{ alias, original, want string }{
		{"map[B]A", "map[N]int", "map[main.N]int"},
		{"[3]B", "[3]N", "[3]main.N"},
		{"func([]*B, ...byte) (rune, [2]A)", "func([]*N, ...uint8) (int32, [2]int)", "func([]*main.N, ...uint8) (int32, [2]int)"},
		{"chan (<-chan B)", "chan (<-chan N)", "chan (<-chan main.N)"},
		{"func(chan<- B, <-chan B)", "func(chan<- N, <-chan N)", "func(chan<- main.N, <-chan main.N)"},
		{"Pair[map[B][]*A, byte]", "Pair[map[N][]*int, uint8]", "main.Pair[map[main.N][]*int,uint8]"},
		{"Pair[func(v B) byte, struct{ F rune }]", "Pair[func(N) uint8, struct{ F int32 }]", "main.Pair[func(main.N) uint8,struct { F int32 }]"},
		{"Pair[any, map[B]struct{}]", "Pair[interface{}, map[N]struct{}]", "main.Pair[interface {},map[main.N]struct {}]"},
		{"struct{ B; Data byte }", "struct{ B; Data uint8 }", "struct { B main.N; Data uint8 }"},
		{`struct{ Data byte "tag" }`, `struct{ Data uint8 "tag" }`, `struct { Data uint8 "tag" }`},
		{"func(interface{ Call(v B) []byte })", "func(interface{ Call(N) []uint8 })", "func(interface { Call(main.N) []uint8 })"},
	} {
		for _, order := range [][2]string{{tc.alias, tc.original}, {tc.original, tc.alias}} {
			t.Run(order[0], func(t *testing.T) {
				for _, p := range statePrograms(t, fmt.Sprintf(src, order[0], order[1])) {
					v, err := invokeGoParity(bindProgram(t, p)("run"), 1)
					if err != nil {
						t.Fatal(err)
					}
					if got := v.Text(); got != tc.want {
						t.Fatalf("got %q, want %q", got, tc.want)
					}
				}
			})
		}
	}
}
