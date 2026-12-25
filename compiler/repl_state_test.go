package compiler

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

func TestReplCompileRollback(t *testing.T) {
	r := NewRepl(nil)
	if _, _, err := r.Eval("type Stable int; var v any=Stable(42)"); err != nil {
		t.Fatal(err)
	}
	ids, step := maps.Clone(r.types.ids), r.types.step
	for i := range 3 {
		// Type checking succeeds. The compiler boxes the local type
		// before finding the unbound declaration in the same unit.
		src := fmt.Sprintf("func Probe(){type Z%d int; _ = any(Z%d(1))}; func Missing()", i, i)
		if _, _, err := r.Eval(src); err == nil || !strings.Contains(err.Error(), "missing function body") {
			t.Fatalf("Eval = %v, want missing body", err)
		}
		if r.types.step != step || !maps.Equal(ids, r.types.ids) {
			t.Fatalf("failed compilation changed type registry: %+v", r.types)
		}
	}
	if _, v, err := r.Eval("v==Stable(42)"); err != nil || len(v) != 2 || v[0] != true {
		t.Fatalf("v==Stable(42) = %v, %v", v, err)
	}
}
