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
