package typetable

import "testing"

func TestValidateDebug(t *testing.T) {
	basic := Node{Kind: "basic", Basic: 2}
	sig := Node{Kind: "signature", Fields: []Field{{Type: 1}}, Results: []Field{{Type: 1}}}
	table := Table{Nodes: []Node{basic, sig}}
	if err := table.ValidateDebug(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []Node{
		{Kind: "named"},
		{Kind: "basic", Basic: DebugUnsafePointer},
		{Kind: "basic", Basic: DebugLastBasic + 1},
		{Kind: "basic", Basic: 1, Local: true},
		{Kind: "signature", Variadic: true},
		{Kind: "signature", Fields: []Field{{Type: 2}}},
		{Kind: "signature", Results: []Field{{Package: 1, Type: 1}}},
	} {
		table.Nodes[1] = n
		if table.ValidateDebug() == nil {
			t.Errorf("accepted %+v", n)
		}
	}
	table.Packages = []Package{{Path: "external"}}
	table.Nodes = nil
	if table.ValidateDebug() == nil {
		t.Error("accepted package references")
	}
}
