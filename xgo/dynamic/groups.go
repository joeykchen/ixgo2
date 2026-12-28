package dynamic

// Groups holds the named slices of a project's work classes. Its zero
// value is ready for use.
type Groups[W any] struct {
	byName map[string]*group[W]
}

type group[W any] struct {
	class   string
	publish func([]*W)
	items   []*W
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

// Items returns the current group in the host's placement order.
func (g *Groups[W]) Items(name string) []*W {
	if group := g.byName[name]; group != nil {
		return group.items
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

// Replace validates every native item before clearing inherited data or
// publishing to the script. Each item owns one script instance, so a
// native object cannot occupy two positions. Empty groups are published.
func Replace[W, Native any](g *Groups[W], name string, values []Native, valid func(*W, string) bool, reset func(*W)) {
	group := g.byName[name]
	if group == nil {
		panic("dynamic: unknown group: " + name)
	}
	items := make([]*W, len(values))
	seen := make(map[*W]bool, len(values))
	for i, v := range values {
		w, _ := any(v).(*W)
		if w == nil || !valid(w, group.class) {
			panic("dynamic: wrong class in group: " + name)
		}
		if seen[w] {
			panic("dynamic: duplicate item in group: " + name)
		}
		seen[w] = true
		items[i] = w
	}
	for _, w := range items {
		reset(w)
	}
	if group.publish != nil {
		group.publish(items)
	}
	group.items = items
}

// Publisher adapts one complete typed slice to the VM's indexed view.
// The view stays live only for the duration of publish.
func Publisher[W any](publish func(int, func(int) any)) func([]*W) {
	return func(items []*W) {
		publish(len(items), func(i int) any { return items[i] })
	}
}
