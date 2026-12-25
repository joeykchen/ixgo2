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
	ids, boxed, last := maps.Clone(r.types.ids), maps.Clone(r.types.boxed), r.types.last
	for i := range 3 {
		// Type checking succeeds. The compiler boxes the local type
		// before finding the unbound declaration in the same unit.
		src := fmt.Sprintf("func Probe(){type Z%d int; _ = any(Z%d(1))}; func Missing()", i, i)
		if _, _, err := r.Eval(src); err == nil || !strings.Contains(err.Error(), "missing function body") {
			t.Fatalf("Eval = %v, want missing body", err)
		}
		if r.types.last != last || !maps.Equal(ids, r.types.ids) || !maps.Equal(boxed, r.types.boxed) {
			t.Fatalf("failed compilation changed type registry: %+v", r.types)
		}
	}
	if _, v, err := r.Eval("v==Stable(42)"); err != nil || len(v) != 2 || v[0] != true {
		t.Fatalf("v==Stable(42) = %v, %v", v, err)
	}
}

func TestReplStatementTypes(t *testing.T) {
	r := NewRepl(nil)
	if _, _, err := r.Eval("var a,b any; func Wrap[T any]()any{type Local int; return Local(2)}"); err != nil {
		t.Fatal(err)
	}
	before, boxed := len(r.types.ids), maps.Clone(r.types.boxed)
	for _, line := range []string{"{type T int; a=Wrap[T]()}", "{type T int; b=Wrap[T]()}"} {
		if _, _, err := r.Eval(line); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.types.ids) != before || !maps.Equal(boxed, r.types.boxed) {
		t.Errorf("retained statement-local signatures: %v", r.types.ids)
	}
	if _, v, err := r.Eval("a!=b"); err != nil || len(v) != 2 || v[0] != true {
		t.Fatalf("a!=b = %v, %v", v, err)
	}
}
