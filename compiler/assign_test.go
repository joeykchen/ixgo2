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

// Save the old index even when an earlier assignment changes it. Each
// destination must receive a separate copy of the same record.
func TestParallelRecordTargets(t *testing.T) {
	const src = `
	type item struct { n int }
	type batch struct { rows [2]item }
	type outer struct { batch }
	var global item
	func run() (result int) {
		var local, captured, indirect item
		read := func() int { return captured.n }
		p := &indirect
		i, row, src := 0, outer{}, item{1}
		i, _, local, captured, global, *p, row.rows[uint(i)] = 1, 0, src, src, src, src, src
		local.n++
		captured.n += 2
		global.n += 3
		p.n += 4
		row.rows[0].n += 5
		if i != 1 || src.n != 1 || row.rows[1].n != 0 { return -1 }
		defer func(){ result += read() * 1000 }()
		return local.n*10000 + global.n*100 + p.n*10 + row.rows[0].n
	}`
	checkStatementResult(t, src, 23456)
}

func TestArrayPointerTargets(t *testing.T) {
	const src = `
	type pointer *[2]int
	type alias = pointer
	func run() int {
		a, b := [2]int{1,2}, [2]int{3,4}
		var p pointer = &a
		var q alias = &b
		p, p[0] = q, 5
		q[1] += a[0]
		var count int
		for range p { count++ }
		for i, _ := range q { count += i }
		return 100*a[0] + 10*b[1] + count
	}`
	checkStatementResult(t, src, 593)
}
