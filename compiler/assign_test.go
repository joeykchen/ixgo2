package compiler

import "testing"

func TestAssignmentTargetPaths(t *testing.T) {
	p, err := Compile("assign.go", `package main
type Row struct { Value int }
func Run() (int, int, int, int, any) {
	base := 1
	p := &base
	*p = 2
	row := Row{}
	row.Value = 3
	items := []int{4}
	items[0] = row.Value + 1
	values := map[int]int{0: 6}
	values[0] += 1
	var boxed any
	boxed = items[0]
	return base, row.Value, items[0], values[0], boxed
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.Call()
	if err != nil {
		t.Fatal(err)
	}
	results := got.Results()
	if len(results) != 5 || results[0].Int() != 2 || results[1].Int() != 3 || results[2].Int() != 4 || results[3].Int() != 7 || results[4].Interface() != 4 {
		t.Fatalf("assignment results = %#v", results)
	}
}
