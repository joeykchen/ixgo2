package list

type Element struct {
	prev, next *Element
	list       *List
	Value      any
}

func (e *Element) Next() *Element { return e.next }
func (e *Element) Prev() *Element { return e.prev }

type List struct {
	head, tail *Element
	size       int
}

func New() *List                { return new(List) }
func (l *List) Init() *List     { *l = List{}; return l }
func (l *List) Front() *Element { return l.head }
func (l *List) Back() *Element  { return l.tail }
func (l *List) Len() int        { return l.size }

func (l *List) link(left, right *Element) {
	if left == nil {
		l.head = right
	} else {
		left.next = right
	}
	if right == nil {
		l.tail = left
	} else {
		right.prev = left
	}
}
func (l *List) insert(e, left, right *Element) *Element {
	e.list = l
	l.link(left, e)
	l.link(e, right)
	l.size++
	return e
}
func (l *List) PushFront(v any) *Element { return l.insert(&Element{Value: v}, nil, l.head) }
func (l *List) PushBack(v any) *Element  { return l.insert(&Element{Value: v}, l.tail, nil) }
func (l *List) InsertBefore(v any, mark *Element) *Element {
	if mark.list != l {
		return nil
	}
	return l.insert(&Element{Value: v}, mark.prev, mark)
}
func (l *List) InsertAfter(v any, mark *Element) *Element {
	if mark.list != l {
		return nil
	}
	return l.insert(&Element{Value: v}, mark, mark.next)
}
func (l *List) Remove(e *Element) any {
	if e.list == l {
		l.link(e.prev, e.next)
		e.prev, e.next, e.list = nil, nil, nil
		l.size--
	}
	return e.Value
}
func (l *List) MoveToFront(e *Element) {
	if e.list == l && e != l.head {
		l.Remove(e)
		l.insert(e, nil, l.head)
	}
}
func (l *List) MoveToBack(e *Element) {
	if e.list == l && e != l.tail {
		l.Remove(e)
		l.insert(e, l.tail, nil)
	}
}
