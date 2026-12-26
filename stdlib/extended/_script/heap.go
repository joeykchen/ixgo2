package heap

// Keep comparisons and swaps in the script so they use the caller's budget.
type Interface interface {
	Len() int
	Less(i, j int) bool
	Swap(i, j int)
	Push(any)
	Pop() any
}

func Init(h Interface) {
	n := h.Len()
	for i := n / 2; i > 0; i-- {
		down(h, i-1, n)
	}
}

func Push(h Interface, x any) {
	h.Push(x)
	n := h.Len()
	restore(h, n-1, n)
}

func Pop(h Interface) any {
	last := h.Len() - 1
	h.Swap(0, last)
	down(h, 0, last)
	return h.Pop()
}

func Remove(h Interface, i int) any {
	last := h.Len() - 1
	if i != last {
		h.Swap(i, last)
		restore(h, i, last)
	}
	return h.Pop()
}

func Fix(h Interface, i int) { restore(h, i, h.Len()) }

// A changed entry can only move in one direction. Appended leaves go up.
func restore(h Interface, i, n int) {
	if down(h, i, n) != i {
		return
	}
	for i > 0 {
		parent := (i - 1) / 2
		if !h.Less(i, parent) {
			return
		}
		h.Swap(parent, i)
		i = parent
	}
}

// Only the first n/2 elements have children.
func down(h Interface, i, n int) int {
	for i < n/2 {
		child := 2*i + 1
		if child+1 < n && h.Less(child+1, child) {
			child++
		}
		if !h.Less(child, i) {
			break
		}
		h.Swap(i, child)
		i = child
	}
	return i
}
