package dynamic

import "slices"

// Groups holds the named slices of a project's work classes. Its zero
// value is ready for use. Do not copy it after the first declaration.
// The host serializes changes to a project.
type Groups[W any] struct {
	byName  map[string]*group[W]
	active  map[*W]struct{} // cached membership of committed groups
	writing bool
	spare   []*W // released storage, never handed to the host
}

type group[W any] struct {
	class   string
	publish func([]*W)
	items   []*W
	pending []*W // non-nil while replacing this group
}

// Declare associates a project field with the prototype for its items.
// Classes and groups share a namespace.
func (g *Groups[W]) Declare(classes map[string]*W, name, class string, publish func([]*W)) {
	if name == "" || classes[class] == nil || classes[name] != nil || g.byName[name] != nil {
		panic("dynamic: invalid group: " + name)
	}
	if g.byName == nil {
		g.byName = make(map[string]*group[W])
	}
	g.byName[name] = &group[W]{class: class, publish: publish}
}

// Items returns a snapshot of the placement order. The work objects stay live.
func (g *Groups[W]) Items(name string) []*W {
	if group := g.byName[name]; group != nil {
		return slices.Clone(group.items)
	}
	return nil
}

// Class returns the group's prototype class or the empty string.
func (g *Groups[W]) Class(name string) string {
	if group := g.byName[name]; group != nil {
		return group.class
	}
	return ""
}

// Contains reports whether a work object is in use by a group. During a
// replacement the current and proposed items must both keep their identity.
func (g *Groups[W]) Contains(w *W) bool {
	if g.active != nil && !g.writing {
		_, ok := g.active[w]
		return ok
	}
	for _, group := range g.byName {
		if slices.Contains(group.items, w) || slices.Contains(group.pending, w) {
			return true
		}
	}
	return false
}

// In the common case reuse the membership index, excluding this
// group's old positions. Nested writes must also respect the previous
// and proposed positions of any group currently in a callback.
func (g *Groups[W]) reserve(dst *group[W], nested bool) bool {
	if g.active == nil || nested {
		if len(dst.pending) == 0 {
			return true
		}
		g.active = make(map[*W]struct{}, len(dst.pending))
		for _, other := range g.byName {
			if other == dst {
				continue
			}
			for _, w := range other.items {
				g.active[w] = struct{}{}
			}
			for _, w := range other.pending {
				g.active[w] = struct{}{}
			}
		}
	} else if len(g.active) == len(dst.items) {
		clear(g.active)
	} else {
		for _, w := range dst.items {
			delete(g.active, w)
		}
	}
	// Every item must add exactly one new position.
	want := len(g.active) + len(dst.pending)
	for _, w := range dst.pending {
		g.active[w] = struct{}{}
	}
	return len(g.active) == want
}

// Replace validates every native item before clearing inherited data or
// publishing to the script. Each item owns one script instance, so a
// native object cannot occupy two positions, even across groups. Empty
// groups are published. Callbacks may read the previous placement. They
// can update other groups using independent items. A panic preserves
// membership but cannot undo the side effects of callbacks.
func Replace[W, Native any](g *Groups[W], name string, values []Native, valid func(*W, string) bool, reset func(*W)) {
	dst := g.byName[name]
	if dst == nil {
		panic("dynamic: unknown group: " + name)
	}
	if dst.pending != nil {
		panic("dynamic: nested group replacement: " + name)
	}
	dst.pending, g.spare = g.spare, nil
	if dst.pending == nil || cap(dst.pending) < len(values) {
		dst.pending = make([]*W, 0, len(values))
	}
	nested := g.writing
	g.writing = true
	committed := false
	defer func() {
		// Discard an index that might contain a failed proposal or the
		// temporary reservations of an enclosing callback.
		if !committed || nested {
			g.active = nil
		}
		clear(dst.pending)
		g.spare, dst.pending = dst.pending[:0], nil
		g.writing = nested
	}()
	for _, v := range values {
		w, _ := any(v).(*W)
		if w == nil || !valid(w, dst.class) {
			panic("dynamic: wrong class in group: " + name)
		}
		dst.pending = append(dst.pending, w)
	}
	if !g.reserve(dst, nested) {
		panic("dynamic: duplicate item in group: " + name)
	}
	for _, w := range dst.pending {
		reset(w)
	}
	if dst.publish != nil {
		dst.publish(slices.Clone(dst.pending))
	}
	dst.items, dst.pending = dst.pending, dst.items
	committed = true
}

// Publisher adapts one complete typed slice to the VM's indexed view.
// The view stays live only for the duration of publish.
func Publisher[W any](publish func(int, func(int) any)) func([]*W) {
	return func(items []*W) {
		publish(len(items), func(i int) any { return items[i] })
	}
}
