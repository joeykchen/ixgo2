package engine

// A one-element slice shares the scalar's address from its first use.
type viewWord interface{ int | byte | uint64 }

type scalarBuffer[T viewWord] [1]T

func (s *scalarBuffer[T]) load() Slot { return Slot{I: int(s[0])} }

func (s *scalarBuffer[T]) store(v Slot) { s[0] = T(v.I) }

func (s *scalarBuffer[T]) address() any { return &s[0] }

// Choose the representation once during lowering, for both the address
// and the eventual slice. Native pointers never enter this table.
type viewOps struct {
	cell  func(int) storageCell
	slice func(Slot, int) Slot
}

func wordViews[T viewWord]() viewOps {
	return viewOps{
		cell:  func(n int) storageCell { return &scalarBuffer[T]{T(n)} },
		slice: func(p Slot, n int) Slot { return Slot{X: viewSlice[T](p, n)} },
	}
}

var ViewTypes = map[Kind]viewOps{
	Integer: wordViews[int](), ByteKind: wordViews[byte](), Uint64Kind: wordViews[uint64](),
}

// Keep the checked source with the immutable text for StringData. The
// local-origin check also rejects strings passed back by another instance.
type stringView struct{ ptr Slot }

func viewSlice[T viewWord](p Slot, n int) []T {
	if p.X == nil && n == 0 {
		return nil
	}
	var a []T
	switch x := p.X.(type) {
	case projectedPointer:
		s := resolvePointer(nil, x.source.X, x.source.I)
		a = s.X.(arrayView).elements().([]T)[x.index:]
	case *Slot:
		if v, ok := x.X.(*scalarBuffer[T]); ok && p.I == 0 {
			a = v[:]
		}
	}
	if a == nil || n > len(a) {
		panic("unsafe view exceeds script storage")
	}
	return a[:n:n]
}

func sequencePointer[T viewWord](s []T, i, elem, width int, indexed, owned bool) Slot {
	if indexed {
		_ = s[i]
	} else if s == nil {
		return Slot{}
	}
	if !owned {
		panic("unsafe.SliceData requires a script slice")
	}
	a := ownArray(s[:cap(s)])
	p := &opaqueAddress{source: Slot{X: viewCell(a)}, array: &ArraySpan{elem, cap(s), width}, index: i}
	return Slot{X: projectedPointer{p}}
}

// Store the compiler's provenance checks, not any instance's backing data.
type ViewPlan struct {
	Op                      string
	Dst, Src, Arg           Reg
	Kind                    Kind
	Element                 int
	Owned, Literal, Indexed bool
}

func (c *ViewPlan) valid(n int) bool {
	if int(max(c.Dst, c.Src, c.Arg)) >= n {
		return false
	}
	switch c.Op {
	case "SliceData":
		return (c.Kind == Integers || c.Kind == ByteSlice) && c.Element > 0 && !c.Literal &&
			(c.Indexed && c.Owned || !c.Indexed && c.Arg == 0)
	case "StringData":
		return c.Kind == Void && c.Element > 0 && !c.Indexed && c.Arg == 0
	}
	if c.Owned || c.Literal || c.Indexed || c.Element != 0 {
		return false
	}
	_, ok := ViewTypes[c.Kind]
	switch c.Op {
	case "cell":
		return ok && c.Src == 0 && c.Arg == 0
	case "Slice":
		return ok
	case "String":
		return c.Kind == ByteKind
	}
	return false
}

func (c *ViewPlan) bind() func([]Slot) {
	ops := ViewTypes[c.Kind]
	switch c.Op {
	case "cell":
		return func(r []Slot) {
			p := r[c.Dst]
			cell := resolvePointer(r, p.X, p.I)
			if cell.X == nil {
				*cell = viewSlot(ops.cell(cell.I))
			}
		}
	case "String", "Slice":
		view := ops.slice
		if c.Op == "String" {
			view = func(p Slot, n int) Slot { return Slot{Text: string(viewSlice[byte](p, n)), X: stringView{p}} }
		}
		return func(r []Slot) {
			addr, size := r[c.Src], r[c.Arg].I
			if size < 0 || size > MaxElements {
				panic(arrayError("unsafe." + c.Op + ": len out of range"))
			}
			if addr.X == nil && size > 0 {
				panic(arrayError("unsafe." + c.Op + ": ptr is nil and len is not zero"))
			}
			r[c.Dst] = view(addr, size)
		}
	case "StringData":
		return func(r []Slot) { r[c.Dst] = c.stringData(r[c.Src]) }
	case "SliceData":
		if c.Kind == Integers {
			return bindSliceData[int](c, 8)
		}
		return bindSliceData[byte](c, 1)
	}
	panic("invalid memory view operation")
}

func (c *ViewPlan) stringData(v Slot) Slot {
	if p, ok := v.X.(stringView); ok && c.Owned {
		return p.ptr
	}
	if v.Text == "" {
		return Slot{}
	}
	if !c.Literal {
		panic("unsafe.StringData requires a script string")
	}
	return sequencePointer([]byte(v.Text), 0, c.Element, 1, false, true)
}

func bindSliceData[T viewWord](c *ViewPlan, width int) func([]Slot) {
	return func(r []Slot) {
		at := 0
		if c.Indexed {
			at = r[c.Arg].I
		}
		r[c.Dst] = sequencePointer(sliceOf[T](r[c.Src].X), at, c.Element, width, c.Indexed, c.Owned)
	}
}

// The VM keeps the original cell and an index, never a numeric address.
// Match the layout used by go/types to fold unsafe.Sizeof constants.
type ArraySpan struct{ Element, Length, Width int }

// Keep the provenance on conversion to *T, even for the first element.
// For ordinary loads and stores reuse the existing checked slice references.
type projectedPointer struct{ *opaqueAddress }

func (p projectedPointer) cell() Slot {
	s := resolvePointer(nil, p.source.X, p.source.I)
	return Slot{X: s.X.(elementOwner).at(p.index)}
}

func shiftAddress(v Slot, n int, sub, wide bool) Slot {
	if n == 0 {
		return v
	}
	p, _ := v.X.(*opaqueAddress)
	if p == nil || p.array == nil || wide && n < 0 {
		panic("invalid unsafe.Pointer offset")
	}
	span := p.array
	if span.Width == 0 || n%span.Width != 0 {
		panic("invalid unsafe.Pointer offset")
	}
	step := n / span.Width
	if sub {
		step = -step
	}
	if step < -p.index || step >= span.Length-p.index {
		panic("unsafe.Pointer offset outside array")
	}
	next := *p
	next.index += step
	return Slot{X: &next}
}
