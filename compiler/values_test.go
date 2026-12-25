package compiler

import "testing"

func TestBoxedArgumentSources(t *testing.T) {
	const src = `
	type count int
	type alias = int
	func pair() (count, *count) { return 3, nil }
	func forward() (any, any) { return pair() }
	func check(x any, rest ...any) bool {
		p, ok := rest[0].(*count)
		return x == count(3) && ok && p == nil
	}
	func run() bool {
		x, y := forward()
		var z, ok any
		z, ok = map[int]count{}[0]
		return check(pair()) && check(x, y) && check(count(3), (*count)(nil)) &&
			z == count(0) && ok == false && any(alias(3)) == 3 && x != any(3)
	}`
	checkValueProgram(t, src)
}

func TestPromotedPointerOwner(t *testing.T) {
	const src = `
	type leaf struct{ n int }
	func (p *leaf) add(x int) { p.n += x }
	type branch struct{ leaf }
	type middle struct{ *branch }
	type tree struct{ *middle }
	var calls int
	func get(t tree) tree { calls++; return t }
	func run() bool {
		old := &branch{leaf{1}}
		t := tree{&middle{old}}
		p := &get(t).n
		get(t).add(2)
		if *p != 3 { return false }
		t.branch, t.n = &branch{leaf{7}}, 5
		*p++
		return calls == 2 && old.n == 6 && t.n == 7 && p == &old.n
	}`
	checkValueProgram(t, src)
}

func TestMissingAggregateStorage(t *testing.T) {
	const src = `
	type record struct{ n int; a [1]int }
	type batch [1]record
	type alias = batch
	func run() bool {
		m := map[int]alias{1: {{a: [1]int{5}, n: 7}}}
		first, ok := m[0]
		if ok { return false }
		first[0].a[0] = 2
		current, ok := m[1]
		if !ok || current[0].n != 7 || current[0].a[0] != 5 { return false }
		ch := make(chan record, 1)
		ch <- current[0]
		close(ch)
		v, ok := <-ch
		if !ok || v.n != 7 || v.a[0] != 5 { return false }
		empty, ok := <-ch
		if ok { return false }
		empty.a[0] = 3
		var zero batch
		return first[0].a[0] == 2 && empty.a[0] == 3 && m[0] == zero && <-ch == zero[0]
	}`
	checkValueProgram(t, src)
}

func checkValueProgram(t *testing.T, src string) {
	t.Helper()
	for i, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("run")
		if v, err := invokeGoParity(f, 1); err != nil || !v.Bool() {
			t.Fatalf("run() with budget 1, reloaded=%t, got %v, %v", i != 0, v, err)
		}
	}
}
