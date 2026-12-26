package typegraph

import (
	"go/types"
	"math/rand"
	"testing"
)

func TestRejectMalformedTables(t *testing.T) {
	basic := node{Kind: "basic", Basic: int(types.Int)}
	for name, table := range map[string]Table{
		"duplicate field": {Nodes: []node{basic, {Kind: "struct", Fields: []field{{Name: "F", Type: 1}, {Name: "F", Type: 1}}}}},
		"wrong receiver":  {Nodes: []node{basic, {Kind: "func", Receiver: &field{Type: 1}}, {Kind: "named", Name: "T", Elem: 1, Methods: []field{{Name: "M", Type: 2}}}}},
		"no receiver":     {Nodes: []node{basic, {Kind: "func"}, {Kind: "named", Name: "T", Elem: 1, Methods: []field{{Name: "M", Type: 2}}}}},

		"old signature": {Nodes: []node{{Kind: "signature"}}},
		"tag":           {Nodes: []node{{Kind: "?"}}},
		"missing":       {Nodes: []node{{Kind: "pointer", Elem: 99}}},
		"cycle":         {Nodes: []node{{Kind: "pointer", Elem: 1}}},
		"basic":         {Nodes: []node{{Kind: "basic", Basic: 999}}},
		"variadic":      {Nodes: []node{{Kind: "func", Variadic: true}}},
		"recursive":     {Nodes: []node{{Kind: "named", Name: "N", Elem: 2}, {Kind: "struct", Fields: []field{{Name: "N", Type: 1}}}}},
		"selfEmbedding": {Nodes: []node{{Kind: "named", Name: "I", Elem: 2}, {Kind: "interface", Embedded: []int{1}}}},
		"method":        {Nodes: []node{{Kind: "interface", Methods: []field{{Name: "M", Type: 1}}}}},
		"negative":      {Nodes: []node{{Kind: "slice", Elem: 2}, {Kind: "array", Elem: 1, Length: -1}}},
		"packages":      {Packages: []pkg{{Path: "p", Name: "p"}, {Path: "p", Name: "p"}}},
		"scope":         {Nodes: []node{{Kind: "basic", Basic: int(types.Int), Local: true}}},
		"repeat":        {Packages: []pkg{{Path: "p", Name: "p"}}, Nodes: []node{{Kind: "named", Name: "T", Package: 1, Elem: 3}, {Kind: "named", Name: "T", Package: 1, Elem: 3}, basic}},
		"absent":        {Nodes: []node{{Kind: "basic", Basic: int(types.Int), Package: 2}}},
		"direction":     {Nodes: []node{basic, {Kind: "chan", Elem: 1, Direction: 99}}},
		"field":         {Nodes: []node{{Kind: "struct", Fields: []field{{Name: "X", Type: 99}}}}},
		"scalar":        {Nodes: []node{basic, {Kind: "func", Variadic: true, Fields: []field{{Type: 1}}}}},
		"nilEmbedding":  {Nodes: []node{{Kind: "interface", Embedded: []int{0}}}},
		"embedding":     {Nodes: []node{{Kind: "interface", Embedded: []int{99}}}},
		"notInterface":  {Nodes: []node{basic, {Kind: "interface", Embedded: []int{1}}}},
		"root":          {Roots: []int{1}},
		"alias":         {Nodes: []node{{Kind: "named", Name: "R", Elem: 1}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, e := table.Decode(); e == nil || got != nil {
				t.Fatal(name, got, e)
			}
		})
	}
}

func TestRandomTypeReferences(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	tags := []string{"named", "pointer", "struct", "func", "interface", "array", "basic", "map", "chan"}
	for range 1000 {
		tab := Table{Nodes: make([]node, 8)}
		for i := range tab.Nodes {
			tab.Nodes[i] = node{Kind: tags[rng.Intn(len(tags))], Name: "T", Elem: rng.Intn(10), Key: rng.Intn(10), Basic: rng.Intn(30), Length: int64(rng.Intn(3) - 1)}
		}
		tab.Decode()
	}
}

func TestTooDeep(t *testing.T) {
	var typ types.Type = types.Typ[types.Int]
	for range maxDepth + 4 {
		typ = types.NewPointer(typ)
	}
	if _, e := Encode(typ); e == nil {
		t.Fatal("oversized graph")
	}
}

func TestEncodeInvalidComponents(t *testing.T) {
	named := func(name string) *types.Named {
		p := types.NewPackage("same", name)
		o := types.NewTypeName(0, p, "T", nil)
		p.Scope().Insert(o)
		return types.NewNamed(o, types.Typ[types.Int], nil)
	}
	for name, inputs := range map[string][]types.Type{
		"conflict": {named("a"), named("b")},
		"invalid":  {types.NewSlice(types.Typ[types.Invalid])},
		"missing":  {types.NewPointer(nil)},
		"array":    {types.NewArray(types.Typ[types.Int], -1)},
		"channel":  {types.NewChan(99, types.Typ[types.Int])},
	} {
		t.Run(name, func(t *testing.T) {
			image, e := Encode(append([]types.Type{nil, types.Typ[types.Int]}, inputs...)...)
			if e == nil || len(image.Roots)+len(image.Nodes)+len(image.Packages) != 0 {
				t.Fatal(image, e)
			}
		})
	}
}

func TestMapKeyLayout(t *testing.T) {
	integer := types.Typ[types.Int]
	recursive := types.NewNamed(types.NewTypeName(0, nil, "Node", nil), nil, nil)
	recursive.SetUnderlying(types.NewStruct([]*types.Var{types.NewField(0, nil, "Next", types.NewPointer(recursive), false)}, nil))
	for _, key := range []types.Type{
		integer, recursive, types.NewChan(types.SendRecv, types.NewSlice(integer)), types.Universe.Lookup("any").Type(),
		types.Typ[types.UntypedNil], types.NewSlice(integer), types.NewMap(integer, integer),
		types.NewSignatureType(nil, nil, nil, nil, nil, false),
		types.NewArray(types.NewSlice(integer), 0),
		types.NewStruct([]*types.Var{types.NewField(0, nil, "_", types.NewSlice(integer), false)}, nil),
	} {
		want := types.Comparable(key)
		if _, err := Encode(types.NewMap(key, integer)); (err == nil) != want {
			t.Errorf("Encode map[%s]int: comparable=%v, err=%v", key, want, err)
		}
		image, err := Encode(key, integer)
		if err != nil {
			t.Fatal(err)
		}
		image.Nodes = append(image.Nodes, node{Kind: "map", Key: image.Roots[0], Elem: image.Roots[1]})
		if _, err := image.Decode(); (err == nil) != want {
			t.Errorf("Decode map[%s]int: comparable=%v, err=%v", key, want, err)
		}
	}
}
