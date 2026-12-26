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
func (d *decoder) unique(fields []field) {
	seen := make(map[string]bool, len(fields))
	for _, f := range fields {
		if f.Name == "_" {
			continue
		}
		id := types.Id(d.pkg(f.Package), f.Name)
		if f.Name == "" || seen[id] {
			reject("empty or duplicate member %q", f.Name)
		}
		seen[id] = true
	}
}

func (d *decoder) methods(id int) []*types.Func {
	n := &d.Nodes[id-1]
	d.unique(n.Methods)
	out := make([]*types.Func, len(n.Methods))
	for j, m := range n.Methods {
		sig, ok := d.resolve(m.Type).(*types.Signature)
		if !ok {
			reject("bad method %q", m.Name)
		}
		if n.Kind == "interface" && sig.Recv() == nil {
			// NewInterfaceType fills in the receiver. Keep the shared signature intact.
			sig = withoutReceiver(sig)
		} else if !d.ownsMethod(id, m) {
			reject("wrong receiver for %s", m.Name)
		}
		out[j] = types.NewFunc(0, d.pkg(m.Package), m.Name, sig)
	}
	return out
}

// The signature is resolved, but its named receiver may still be incomplete.
func (d *decoder) ownsMethod(id int, m field) bool {
	recv := d.Nodes[m.Type-1].Receiver
	if recv == nil {
		return false
	}
	r := &d.Nodes[recv.Type-1]
	if d.Nodes[id-1].Kind == "interface" {
		return r.Kind == "named" && r.Elem == id
	}
	return recv.Type == id || r.Kind == "pointer" && r.Elem == id
}
