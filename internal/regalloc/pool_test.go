package regalloc

import "testing"

func TestNestedResults(t *testing.T) {
	var p Pool[string]
	var next uint16
	fresh := func() uint16 { next++; return next }
	never := func() uint16 { t.Fatal("unused register was not recycled"); return 0 }
	outer := p.Mark()
	a := p.Slot(Integer, fresh)
	inner := p.Mark()
	b := p.Slot(Integer, fresh)
	c := p.Slot(Integer, fresh)
	x := p.Window("if", fresh)
	y := p.Window("fi", fresh)
	p.Keep(inner, c)
	if p.Live(Integer) != 2 || p.Slot(Integer, never) != b || p.Window("fi", never) != y || p.Window("if", never) != x {
		t.Fatal("mixed live values or incompatible windows")
	}
	p.Keep(outer, x)
	if p.Slot(Integer, never) != a || p.Window("fi", never) != y || p.Window("if", fresh) == x {
		t.Fatal("did not preserve the result window")
	}
	p.Restore(outer)
	if p.Mark() != outer {
		t.Fatal("outer scope not restored")
	}
	first, second := p.Window("if", never), p.Window("if", never)
	if first == second || first != x && second != x {
		t.Fatal("outer scope did not release its result")
	}
}

func TestReturnLocal(t *testing.T) {
	var p Pool[int]
	mark := p.Mark()
	for k := range classes {
		p.Slot(k, func() uint16 { return uint16(k) })
	}
	p.Keep(mark, 42)
	if p.Mark() != mark {
		t.Fatal("non-temporary result kept temporaries live")
	}
}
