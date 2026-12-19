package host

import (
	"fmt"
	"testing"
)

func TestScopeDefaults(t *testing.T) {
	type source map[string]string
	type fingerprint string
	type method func()
	const key = "test.org/control.(*T).Run"
	files := source{"zz": "2", "aa": "1"}
	call := method(func() {})
	bindings := map[string]any{"lib": files, key: call}
	var d ScopeDefaults[source, fingerprint, method]
	d.Init(bindings, []string{"(*test.org/control.T).Run"})
	path, id := d.Capture(bindings, "lib.With")
	if path != "lib" || id != "3e5f1f50ea20d0e03139b6c945d27b3e38e9698ce0ba72a6ade1f9595e5e91d1" {
		t.Fatal(path, id)
	}
	// Pin the serialized order of dependency names, files and package IDs.
	digest := d.Digest("lib.With", "lib.Done", 9, false, true, true)
	if fmt.Sprintf("%x", digest) != "35be76e014980afcc68659cf5b412f796a9b23192d597c2de28af7cfab7508bb" {
		t.Fatalf("unexpected scope digest %x", digest)
	}
	same := func(want, got any) bool { return want != nil && got != nil }
	if !d.Matches(bindings, nil, false, same) {
		t.Fatal("missing canonical method binding")
	}
	files["aa"] = "changed"
	if d.Matches(bindings, nil, false, same) {
		t.Fatal("aliased caller source")
	}
	bindings["lib"] = fingerprint(id)
	if d.Matches(bindings, nil, false, same) || !d.Matches(bindings, nil, true, same) {
		t.Fatal("only a load may match a fingerprint")
	}
	if d.Matches(bindings, map[string]source{"test.org/control": nil}, true, same) {
		t.Fatal("matched a patched method package")
	}
	delete(bindings, key)
	if d.Matches(bindings, nil, true, same) {
		t.Fatal("matched a removed dependency")
	}
}

func TestScopeNames(t *testing.T) {
	names := make(ScopeNames)
	for _, exit := range []string{"A", "B"} {
		if err := names.Add("With", exit, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{{"A", "C"}, {"With", "B"}, {"C", "With"}, {"C", "C"}, {"", "C"}} {
		if err := names.Add(pair[0], pair[1], nil); err == nil {
			t.Fatal("accepted", pair)
		}
	}
	if err := names.Add("With", "C", func(func()) {}); err == nil {
		t.Fatal("mixed script and host invokers")
	}
}
