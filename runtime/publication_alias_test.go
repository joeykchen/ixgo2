package runtime_test

import (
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
	for _, tc := range []struct{ binding, contract string }{{key, key}, {alias, alias}, {alias, key}, {key, other}, {other, alias}} {
		t.Run(tc.binding+"-"+tc.contract, func(t *testing.T) {
			bindings := x.Bindings{tc.binding: method}
			contracts := map[string]string{tc.contract: "v1"}
			h := x.PublicationHost{Entries: []string{"Run"}, Bindings: bindings, Contracts: contracts}
			_, m, err := h.Inspect(data)
			if err != nil || len(m.Imports) != 1 || m.Imports[0].Name != key || m.Imports[0].Contract != "v1" {
				t.Fatal(err, m.Imports)
			}
			for _, name := range []string{key, alias, other} {
				if h.Contract(name) != "v1" {
					t.Fatalf("missing contract for %q", name)
				}
			}
			upgraded, err := (x.PublicationHost{Entries: h.Entries}).WithExtensions(x.ExtensionSpec{
				PackagePath: path, Bindings: func() x.Bindings { return bindings },
				Contracts: func() map[string]string { return map[string]string{tc.contract: "v2"} },
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := upgraded.Load(data, m); err == nil {
				t.Fatal("accepted changed method contract")
			}
			if bindings[tc.binding] == nil || contracts[tc.contract] != "v1" {
				t.Fatal("changed supplied maps")
			}
		})
	}
	h := x.PublicationHost{Entries: []string{"Run"}, Bindings: x.Bindings{alias: method},
		DefaultContract: func(name string) string {
			if name != key {
				t.Fatalf("unexpected default lookup: %s", name)
			}
			return "default"
		}}
	if h.Contract(alias) != "default" {
		t.Fatal("missing default contract")
	}
	h.Contracts = map[string]string{other: ""}
	if _, m, err := h.Inspect(data); err != nil || len(m.Imports) != 1 || m.Imports[0].Contract != "" {
		t.Fatal("empty override lost", m, err)
	}
	h.Contracts[key] = "different"
	if _, _, err := h.Inspect(data); err == nil {
		t.Fatal("accepted conflicting revisions")
	}
}
