// Package memo selects recursive calls eligible for caching and composes
// their effects. Callers retain control over bytecode and receiver storage.
package memo

// MaxArgs bounds the scalar key and the forwarding map alike.
const MaxArgs = 4

// A zero source has no proven origin. Other sources are one-based
// parameter numbers in the caller, indexed by the callee's argument.
type Call struct {
	Target  uint16
	Sources [MaxArgs]uint16
	caller  uint16
}

// Graph contains locally proven candidates, never live interpreter state.
// A nil Update denotes a pure value method.
type Graph map[uint16]*Node

type Node struct {
	Calls   []Call
	Update  *Update
	callers []*Call
	pending int
	group   uint16
	seen    bool
}

// Pure calls stay pure. Updates must forward the destination and agree
// on the transform. Snapshot fields are merged across the group later.
func (c *Call) compatible(from, to *Update) bool {
	if from == nil || to == nil {
		return from == to
	}
	return c.Sources[to.Param] == from.Param+1 && from.Mode == to.Mode &&
		(from.Exact() || from.Fields[0] == to.Fields[0])
}

func (g Graph) prune() {
	// Remove each unsafe node once, retaining its incoming edges until
	// rejection has reached all transitive callers.
	var rejected []*Node
	reject := func(id uint16) {
		if m := g[id]; m != nil {
			delete(g, id)
			rejected = append(rejected, m)
		}
	}
	var readers []*Node
candidates:
	for id, m := range g {
		for j := range m.Calls {
			edge := &m.Calls[j]
			next := g[edge.Target]
			if next == nil || !edge.compatible(m.Update, next.Update) {
				reject(id)
				continue candidates
			}
			edge.caller = id
			next.callers = append(next.callers, edge)
		}
		if m.Update != nil && m.Update.Input != 0 {
			readers = append(readers, m)
		}
	}
	// Propagate read-only inputs back through helpers, rejecting aliases
	// and callers requiring two distinct input keys.
	for j := 0; j < len(readers); j++ {
		m := readers[j]
		for _, edge := range m.callers {
			caller := g[edge.caller]
			if caller == nil {
				continue
			}
			from := caller.Update
			source := edge.Sources[m.Update.Input-1]
			if source == 0 || source == from.Param+1 || from.Input != 0 && source != from.Input {
				reject(edge.caller)
			} else if from.Input == 0 {
				from.Input = source
				readers = append(readers, caller)
			}
		}
	}
	for j := 0; j < len(rejected); j++ {
		for _, edge := range rejected[j].callers {
			reject(edge.caller)
		}
	}
	// Kosaraju's reverse pass visits callers before callees. A surviving
	// incoming edge from another group therefore identifies a needed helper.
	order := g.finishOrder()
	var group []uint16
	for i := len(order) - 1; i >= 0; i-- {
		id := order[i]
		node := g[id]
		if node == nil || !node.seen {
			continue
		}
		node.seen, node.group = false, id
		group = append(group[:0], id)
		needed, edges := false, 0
		for j := 0; j < len(group); j++ {
			for _, call := range g[group[j]].callers {
				from := g[call.caller]
				if from == nil {
					continue
				}
				if from.seen {
					from.seen, from.group = false, id
					group = append(group, call.caller)
				}
				if from.group == id {
					edges++
				} else {
					needed = true
				}
			}
		}
		// In a cycle every member makes at least one internal call.
		// An extra edge means a branch, even if both sites call the same target.
		if !needed && edges <= len(group) {
			for _, member := range group {
				delete(g, member)
			}
		}
	}
}

// Use an explicit stack so the host stack is independent of script depth.
func (g Graph) finishOrder() []uint16 {
	order := make([]uint16, 0, len(g))
	var stack []uint16
	push := func(id uint16) {
		if n := g[id]; !n.seen {
			n.seen, n.pending = true, len(n.Calls)
			stack = append(stack, id)
		}
	}
	for root := range g {
		push(root)
		for len(stack) > 0 {
			i := len(stack) - 1
			id := stack[i]
			node := g[id]
			if node.pending > 0 {
				node.pending--
				push(node.Calls[node.pending].Target)
				continue
			}
			order = append(order, id)
			stack = stack[:i]
		}
	}
	return order
}

// component collects the surviving callers and callees sharing a snapshot.
// Every component already contains a branching cycle: prune only retains
// other groups if an earlier surviving group needs them.
func (g Graph) component(root uint16) (ids []uint16) {
	include := func(id uint16) {
		if node := g[id]; node != nil && !node.seen {
			ids = append(ids, id)
			node.seen = true
		}
	}
	include(root)
	for i := 0; i < len(ids); i++ {
		next := g[ids[i]]
		for _, edge := range next.callers {
			include(edge.caller)
		}
		for _, call := range next.Calls {
			include(call.Target)
		}
	}
	return
}
