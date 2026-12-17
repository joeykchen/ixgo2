// Package regalloc manages temporary registers during bytecode emission.
package regalloc

import "slices"

// Class separates partial writes to different parts of a register.
type Class uint8

const (
	Whole Class = iota // the instruction overwrites the entire register
	Integer
	Float
	Bool
	classes
)

// Pool reuses scalar slots by class and contiguous windows by shape.
// The emitter supplies fresh registers only on a miss. A shape must
// identify both the width and storage of every slot in its window.
type Pool[S comparable] struct {
	slots   [classes][]uint16
	live    [classes]uint16
	windows []window[S]
	free    map[S][]uint16
}

type window[S comparable] struct {
	base  uint16
	shape S
}

type Mark struct {
	slots   [classes]uint16
	windows int
}

func (p *Pool[S]) Mark() Mark              { return Mark{p.live, len(p.windows)} }
func (p *Pool[S]) Live(class Class) uint16 { return p.live[class] }

func (p *Pool[S]) Slot(class Class, fresh func() uint16) uint16 {
	i := p.live[class]
	if int(i) == len(p.slots[class]) {
		p.slots[class] = append(p.slots[class], fresh())
	}
	p.live[class]++
	return p.slots[class][i]
}

func (p *Pool[S]) Window(shape S, fresh func() uint16) uint16 {
	var base uint16
	if list := p.free[shape]; len(list) > 0 {
		base = list[len(list)-1]
		p.free[shape] = list[:len(list)-1]
	} else {
		if p.free == nil {
			p.free = make(map[S][]uint16)
		}
		base = fresh()
	}
	p.windows = append(p.windows, window[S]{base, shape})
	return base
}

func (p *Pool[S]) Restore(mark Mark) {
	for _, w := range p.windows[mark.windows:] {
		p.free[w.shape] = append(p.free[w.shape], w.base)
	}
	p.windows = p.windows[:mark.windows]
	p.live = mark.slots
}

// Keep releases everything since mark except the result. Reorder the
// pool, never the registers in an already emitted instruction or tuple.
func (p *Pool[S]) Keep(mark Mark, result uint16) {
	if p.Mark() == mark {
		return
	}
	for k, n := range mark.slots {
		slots := p.slots[k][n:p.live[k]]
		if i := slices.Index(slots, result); i >= 0 {
			slots[i], slots[0] = slots[0], slots[i]
			mark.slots[k]++
			p.Restore(mark)
			return
		}
	}
	windows := p.windows[mark.windows:]
	for i, w := range windows {
		if w.base == result {
			windows[i], windows[0] = windows[0], windows[i]
			mark.windows++
			break
		}
	}
	p.Restore(mark)
}
