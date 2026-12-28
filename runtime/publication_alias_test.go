package runtime_test

import (
	"maps"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestPublicationMethodIdentity(t *testing.T) {
	const path = "example.org/v2"
	const key = path + ".Number.Read"
	const alias = "(" + path + ".Number).Read"
	const other = path + ".(Number).Read"
	method := x.DirectMethod(func(c x.MethodCall) x.Value { return x.Int(c.Receiver().Int() + 1) })
	files := x.SourcePackage{"n.go": "package seq; type Number int; func(n Number) Read() int {return int(n)}"}
	p := ixgotest.Compile(t, "import \"example.org/v2\"; func Run()int{return seq.Number(3).Read()}", x.Bindings{path: files, key: method})
	data := ixgotest.Marshal(t, p)
	bindings := x.Bindings{key: method}
	contracts := map[string]uint64{key: 1}
	player := ixgotest.Player(t, bindings, "Run")
	player.Contracts = contracts
	_, m, err := player.Inspect(data)
	if err != nil || len(m.Imports) != 1 || m.Imports[0].Name != key || m.Imports[0].Contract != 1 {
		t.Fatal(err, m.Imports)
	}
	upgraded := x.Host{Entries: player.Entries}
	upgraded.Extensions = []x.ExtensionSpec{{
		PackagePath: path, Bindings: func() x.Bindings { return bindings },
		Contracts: maps.All(map[string]uint64{key: 2}),
	}}
	if _, _, err := upgraded.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if _, err := upgraded.Load(data, m); err == nil {
		t.Fatal("accepted changed method contract")
	}
	if bindings[key] == nil || contracts[key] != 1 {
		t.Fatal("changed supplied maps")
	}
	for _, name := range []string{alias, other} {
		bad := x.SharedHost(x.LoadOptions{}, x.Bindings{name: method})
		bad.Entries = player.Entries
		if _, _, err := bad.Inspect(data); err == nil {
			t.Errorf("accepted method binding %q", name)
		}
		bad = player
		bad.Contracts = map[string]uint64{name: 1}
		if _, _, err := bad.Inspect(data); err == nil {
			t.Errorf("accepted method contract %q", name)
		}
	}
	h := ixgotest.Player(t, bindings, "Run")
	h.DefaultContract = func(name string) uint64 {
		if name != key {
			t.Fatalf("unexpected default lookup: %s", name)
		}
		return 1
	}
	if _, m, err := h.Inspect(data); err != nil || m.Imports[0].Contract != 1 {
		t.Fatal("missing default contract")
	}
	h.Contracts = map[string]uint64{key: 0}
	if _, m, err := h.Inspect(data); err != nil || len(m.Imports) != 1 || m.Imports[0].Contract != 0 {
		t.Fatal("empty override lost", m, err)
	}
}
