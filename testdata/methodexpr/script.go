package methodexpr

type Base struct{ N int }
type Outer struct{ Base }
type Nested struct{ Outer }
type PointerOuter struct{ *Base }
type Reader interface{ Value(int) int }
type ViaInterface struct{ Reader }
type Catcher interface{ Catch(*int) }
type ViaCatcher struct{ Catcher }

func (b Base) Value(n int) int {
	b.N += n
	return b.N
}

func (b *Base) Pointer(n int) int {
	if b == nil {
		return -1
	}
	b.N += n
	return b.N
}

func (b Base) Pair(ns ...int) (int, int) {
	for _, n := range ns {
		b.N += n
	}
	return b.N, len(ns)
}

func Exercise(n int) []int {
	o := Nested{Outer{Base{n}}}
	p := PointerOuter{&o.Base}
	value, add := Outer.Value, (*Outer).Pointer
	a := value(o.Outer, 1)
	b := add(&o.Outer, 2)
	c := (*Base).Value(&o.Base, 3)
	d := PointerOuter.Pointer(p, 4)
	e := PointerOuter.Value(p, 5)
	f := (*Nested).Value(&o, 6)
	pair := Nested.Pair
	g, h := pair(o, 1, 2, 3)
	i := ViaInterface.Value(ViaInterface{o.Base}, 7)
	return []int{a, b, c, d, e, f, g, h, i, o.N, nilReceiver(n), deferred(n)}
}

func nilReceiver(which int) (result int) {
	defer func() {
		if recover() != nil {
			result = -2
		}
	}()
	var b *Base
	var p PointerOuter
	switch which {
	case 0:
		return (*Base).Value(b, 0)
	case 1:
		return (*Base).Pointer(b, 0)
	case 2:
		return PointerOuter.Value(p, 0)
	case 3:
		return PointerOuter.Pointer(p, 0)
	case 4:
		return (*Outer).Pointer(nil, 0)
	case 5:
		return ViaInterface.Value(ViaInterface{b}, 0)
	default:
		return ViaInterface.Value(ViaInterface{}, 0)
	}
}

func (b Base) Catch(out *int) {
	if recover() != nil {
		*out = b.N
	}
}

func (b Base) Relay(out *int) {
	b.Catch(out)
}

func deferred(n int) (result int) {
	o := Outer{Base{n}}
	defer func() {
		if recover() != nil {
			result = -1
		}
	}()
	switch n {
	case 0:
		defer Outer.Relay(o, &result)
	case 1:
		defer (*Base).Catch(&o.Base, &result)
	case 2:
		defer Outer.Catch(o, &result)
	case 3:
		catch := (*Outer).Catch
		defer catch(&o, &result)
	case 4:
		defer ViaCatcher.Catch(ViaCatcher{&o}, &result)
	default:
		defer o.Catch(&result)
	}
	o.N += 10
	panic(1)
}
