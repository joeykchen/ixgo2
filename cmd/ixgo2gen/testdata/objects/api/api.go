package api

type Named interface {
	Name() string
	Pass(*Item) *Item
}
type Sized interface{ Size() int }
type Item struct{ N int }

func (p *Item) Name() string {
	if p == nil {
		return "typed nil"
	}
	return "item"
}
func (p *Item) Add(n int) int  { p.N += n; return p.N }
func (p *Item) Self() *Item    { return p }
func (p *Item) AsNamed() Named { return p }

func (p *Item) Pass(v *Item) *Item { return v }
func (p *Item) Size() int          { return p.N }
func (p *Item) Same(v Named) bool  { return v == p }
func Size(v Sized) int {
	if v == nil {
		return -1
	}
	return v.Size()
}

type Other struct{ ID int }

func (*Other) Pass(v *Item) *Item { return v }
func (*Other) Name() string       { return "other" }

type hidden struct{}

func (hidden) Pass(v *Item) *Item { return v }
func (hidden) Name() string       { return "hidden" }

func Identity(p *Item) *Item { return p }
func Read(n Named) string {
	if n == nil {
		return "nil"
	}
	return n.Name()
}
func Choose(p *Item, mode int) Named {
	switch mode {
	case 0:
		return nil
	case 1:
		return p
	case 2:
		return new(Other)
	default:
		return hidden{}
	}
}

type Key int16

func LastCode(keys ...Key) Key {
	if keys == nil {
		return -1
	}
	if len(keys) == 0 {
		return -2
	}
	return keys[len(keys)-1]
}

type Code int16

func (p *Item) Select(keys ...int) (Code, *Item, Named) {
	if keys == nil {
		return 0, nil, (*Item)(nil)
	}
	return Code(keys[0]), p, p
}
func Labels(p *Item, labels ...string) ([]string, error) {
	if p == nil {
		return nil, hidden{}
	}
	return labels, nil
}
func (hidden) Error() string { return "missing item" }

func (p *Item) Transform(fn func([2]int, map[string]int) (map[string]int, [2]int)) bool {
	if fn == nil {
		return false
	}
	a := [2]int{1, 2}
	m := map[string]int{"x": 1}
	out, b := fn(a, m)
	if out == nil || a[0] != 1 || b[0] != 2 || m["x"] != 2 {
		return false
	}
	out["x"]++
	empty, _ := fn(a, nil)
	return m["x"] == 3 && empty == nil
}

// Batch keeps a value header over shared elements.
type Batch struct{ Items []int }

func (p *Batch) Append(n int)        { p.Items = append(p.Items, n) }
func (p *Batch) Clear()              { p.Items = p.Items[:0] }
func (p *Batch) CopyFrom(src *Batch) { p.Items = append([]int(nil), src.Items...) }

// Exercise the same edit through direct, multi-result and shared receiver bindings.
func (p *Batch) Edit(after any) {
	p.Items[0]++
	p.Append(3)
	after.(func())()
}
func (p *Batch) EditResult(after any) bool    { p.Edit(after); return true }
func (p *Batch) EditWith(_ *Batch, after any) { p.Edit(after) }
