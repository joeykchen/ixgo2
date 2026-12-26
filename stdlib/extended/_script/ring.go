package ring

type Ring struct {
	next, prev *Ring
	Value      any
}

func connect(a, b *Ring) { a.next, b.prev = b, a }

func New(n int) *Ring {
	if n <= 0 {
		return nil
	}
	head := new(Ring)
	tail := head
	for i := 1; i < n; i++ {
		connect(tail, new(Ring))
		tail = tail.next
	}
	connect(tail, head)
	return head
}

func (r *Ring) Next() *Ring {
	if r.next == nil {
		connect(r, r)
	}
	return r.next
}

func (r *Ring) Prev() *Ring {
	r.Next()
	return r.prev
}

func (r *Ring) Move(n int) *Ring {
	if r.next == nil {
		return r.Next()
	}
	for ; n > 0; n-- {
		r = r.next
	}
	for ; n < 0; n++ {
		r = r.prev
	}
	return r
}

// Saving both neighbors before splicing also handles two nodes of one ring.
func (r *Ring) Link(s *Ring) *Ring {
	next := r.Next()
	if s != nil {
		prev := s.Prev()
		connect(r, s)
		connect(prev, next)
	}
	return next
}

func (r *Ring) Unlink(n int) *Ring {
	if n <= 0 {
		return nil
	}
	return r.Link(r.Move(n + 1))
}

func (r *Ring) Len() int {
	if r == nil {
		return 0
	}
	n := 1
	for p := r.Next(); p != r; p = p.next {
		n++
	}
	return n
}

func (r *Ring) Do(f func(any)) {
	if r == nil {
		return
	}
	f(r.Value)
	for p := r.Next(); p != r; p = p.next {
		f(p.Value)
	}
}
