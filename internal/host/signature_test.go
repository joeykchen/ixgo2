package host

import (
	"slices"
	"testing"
)

func TestCallbackKeys(t *testing.T) {
	const tag = `struct{"N"false"\")func()("int;}`
	for _, tc := range []struct {
		key    string
		input  bool
		nested []string
	}{
		{"func(" + tag + ",)()", false, nil},
		{`func(struct{"F"false"func()()"int;},)()`, false, nil},
		{"func(" + tag + ",func()(),)()", true, []string{"func()()"}},
		{"func()(func()(),)", false, []string{"func()()"}},
		{"func...(func(func()(),)(),)()", true, []string{"func()()", "func(func()(),)()"}},
	} {
		if got := HasCallbackInput(map[string]int{tc.key: 1}); got != tc.input {
			t.Errorf("HasCallbackInput(%q) = %t, want %t", tc.key, got, tc.input)
		}
		if got := slices.Collect(NestedCallbacks(tc.key)); !slices.Equal(got, tc.nested) {
			t.Errorf("NestedCallbacks(%q) = %q, want %q", tc.key, got, tc.nested)
		}
	}
}
