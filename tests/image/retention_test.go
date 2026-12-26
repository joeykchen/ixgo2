package image_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestExplainEntryPoints(t *testing.T) {
	p := ixgotest.Compile(t, `
 func unused(){}
 var n int
 func init(){ n=1 }
 func helper()int{return n}
 func indirect()int{return 40}
 func apply(f func()int)int{return f()}
 func finish(){}
 func worker(){}
 func Run()int{defer finish(); go worker(); return helper()+apply(indirect)+helper()}
 func Other()int{return helper()}
 `, nil)
	for _, entries := range [][]string{nil, {"Run", "missing"}} {
		if rows, err := x.ExplainEntryPoints(p, entries...); err == nil || rows != nil {
			t.Fatal("accepted invalid roots", entries, rows)
		}
	}
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		before, err := x.MarshalEntryPoints(prog, "Run", "Other")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := x.ExplainEntryPoints(prog, "Run", "Run", "Other")
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"Run": "entry", "Other": "entry", "init": "init", "finish": "instruction.defer",
			"worker": "instruction.go", "helper": "instruction.call", "apply": "instruction.call", "indirect": "literal.closure",
		}
		for _, row := range rows {
			parent := 0
			if row.Reason == "entry" || row.Reason == "init" {
				parent = -1
			}
			if row.Parent != parent || want[row.Name] != row.Reason {
				t.Fatal(row)
			}
			delete(want, row.Name)
		}
		if len(want) > 0 {
			t.Fatal("missing functions", want)
		}
		after, err := x.MarshalEntryPoints(prog, "Run", "Other")
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("diagnostics changed image", err)
		}
		q, err := x.LoadBytecode(after)
		if err != nil {
			t.Fatal(err)
		}
		published, original := q.ExplainPlan(), prog.ExplainPlan()
		if len(rows) != len(published) || len(rows) >= len(original) || q.HasFunction("unused") {
			t.Fatal(rows)
		}
		for id, row := range rows {
			if row.Name != published[id].Name || row.Name != original[row.OriginalID].Name || row.Parent >= id || row.Instructions <= 0 {
				t.Fatal(id, row)
			}
		}
		again, err := x.ExplainEntryPoints(prog, "Run", "Other")
		if err != nil || !slices.Equal(again, rows) {
			t.Fatal("unstable discovery order", err, again)
		}
		if got := ixgotest.Run(t, q, "Run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}

func TestExplainEntryReflection(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 import "reflect"
 type Item struct{N int}
 func(v Item) Read()int{return v.N}
 func unused(){}
 func Run()int{return int(reflect.ValueOf(Item{42}).MethodByName("Read").Call(nil)[0].Int())}
 `)
	rows, err := x.ExplainEntryPoints(p, "Run")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, row := range rows {
		if row.Parent < 0 {
			counts[row.Reason]++
		}
		if row.Reason == "reflect.wrapper" && !row.MethodWrap {
			t.Fatal(row)
		}
	}
	for _, reason := range []string{"receiver.method", "reflect.invoke", "reflect.wrapper"} {
		if counts[reason] == 0 {
			t.Fatalf("missing %s in %v", reason, counts)
		}
	}
}
