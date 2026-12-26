package typegraph

import "go/types"

type layoutState uint8

const (
	layoutUnseen layoutState = iota
	layoutVisiting
	layoutValidKey
	layoutInvalidKey
)

// A layout walk checks recursive definitions and key comparability together.
// Pointers and channels are comparable regardless of what they refer to.
func (t Table) validate() {
	state := make([]layoutState, len(t.Nodes)+1)
	var visit func(int, int) layoutState
	visit = func(id, depth int) layoutState {
		if id <= 0 || id >= len(state) || depth > maxDepth {
			reject("bad layout reference %d", id)
		}
		switch state[id] {
		case layoutVisiting:
			reject("recursive layout at node %d", id)
		case layoutUnseen:
			state[id] = layoutVisiting
		default:
			return state[id]
		}
		n := &t.Nodes[id-1]
		if n.Package < 0 || n.Package > len(t.Packages) {
			reject("unknown package %d", n.Package)
		}
		if n.Kind != "named" && n.Local {
			reject("local scope on %s", n.Kind)
		}
		key := layoutValidKey
		switch n.Kind {
		case "chan":
			if n.Direction < int(types.SendRecv) || n.Direction > int(types.RecvOnly) {
				reject("invalid channel direction")
			}
		case "basic":
			if n.Basic <= int(types.Invalid) || n.Basic >= len(types.Typ) {
				reject("invalid basic type")
			}
			if !types.Comparable(types.Typ[n.Basic]) {
				key = layoutInvalidKey
			}
		case "slice", "map", "func", "tuple":
			key = layoutInvalidKey
		case "named", "array":
			if n.Kind == "array" && n.Length < 0 {
				reject("invalid array length")
			}
			key = visit(n.Elem, depth+1)
		case "struct":
			for _, f := range n.Fields {
				if visit(f.Type, depth+1) == layoutInvalidKey {
					key = layoutInvalidKey
				}
			}
		case "interface":
			for _, e := range n.Embedded {
				visit(e, depth+1)
				k := &t.Nodes[e-1]
				if k.Kind == "named" {
					k = &t.Nodes[k.Elem-1]
				}
				if k.Kind != "interface" && k.Kind != "error" {
					reject("embedded type is not an interface")
				}
			}
		}
		state[id] = key
		return key
	}
	for j := range t.Nodes {
		visit(j+1, 0)
		n := &t.Nodes[j]
		if n.Kind == "map" && visit(n.Key, 0) == layoutInvalidKey {
			reject("invalid map key at node %d", n.Key)
		}
	}
}

// Parameters may repeat or be unnamed. Struct fields and methods
// must instead be unique by package-qualified Go identifier.
func members[T types.Object](fs []field, build func(int, field) T) []T {
	seen := make(map[string]bool, len(fs))
	out := make([]T, len(fs))
	for i, f := range fs {
		obj := build(i, f)
		out[i] = obj
		if obj.Name() == "_" {
			continue
		}
		id := obj.Id()
		if obj.Name() == "" || seen[id] {
			reject("empty or duplicate member %q", obj.Name())
		}
		seen[id] = true
	}
	return out
}

func (d *decoder) methods(id int) []*types.Func {
	n := &d.Nodes[id-1]
	return members(n.Methods, func(_ int, m field) *types.Func {
		sig, ok := d.resolve(m.Type).(*types.Signature)
		if !ok {
			reject("bad method %q", m.Name)
		}
		// Check the encoded receiver because named types can still be incomplete.
		recv := d.Nodes[m.Type-1].Receiver
		if n.Kind == "interface" && recv == nil {
			// NewInterfaceType fills in the receiver. Keep the shared signature intact.
			sig = withoutReceiver(sig)
		} else if recv == nil || !d.ownsMethod(id, recv.Type) {
			reject("wrong receiver for %s", m.Name)
		}
		return types.NewFunc(0, d.pkg(m.Package), m.Name, sig)
	})
}

func (d *decoder) ownsMethod(id, recv int) bool {
	r := &d.Nodes[recv-1]
	if d.Nodes[id-1].Kind == "interface" {
		return r.Kind == "named" && r.Elem == id
	}
	return recv == id || r.Kind == "pointer" && r.Elem == id
}
