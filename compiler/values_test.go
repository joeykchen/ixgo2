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
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("run")
		if v, err := invokeGoParity(f, 1); err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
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
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("run")
		if v, err := invokeGoParity(f, 1); err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}
