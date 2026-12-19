package memo

import "github.com/joeykchen/ixgo2/internal/vm"

// MaxFields bounds snapshot keys and independent updates separately.
const MaxFields = 4

// Update describes one destination shared by every call in a group.
// Param is zero-based. Input is an optional one-based read-only parameter.
type Update struct {
	Param, Input uint16
	Mode         Mode
	Count, Keys  uint8
	Fields       [2 * MaxFields]Field
	seeded       bool
	stores       map[int]store
}

// Field holds an exact key or an independent effect. Kind records the
// storage used by snapshots. A single transform needs only its path and effect.
type Field struct {
	Path   Path
	Kind   vm.Kind
	Effect Effect
}

// Path holds one-based field indices, without pointer indirections.
type Path [4]uint16

// Effect records a transform and optional final narrowing. For FloatSum,
// a nonzero Width means single precision.
type Effect struct {
	Mode  Mode
	Width uint16
}

type store struct {
	column  uint8 // local field index until bindFields resolves the shared column
	op      vm.ExecOpcode
	operand uint16
}

func (u *Update) Exact() bool      { return u != nil && u.Mode == Snapshot }
func (u *Update) Transforms() bool { return u != nil && u.Mode != Snapshot }
func (u *Update) Mixed() bool      { return u.Keys < u.Count }
func (u *Update) Effects() []Field { return u.Fields[u.Keys:u.Count] }
func (u *Update) Records() bool    { return u != nil && (u.Mode != Snapshot || u.stores != nil) }

// Finalize checks the entire call graph before binding the shared layout.
// Older images may request a safe plan for a linear recursion.
func (graph Graph) Finalize(restoring bool) {
	graph.prune(restoring)
	for id, node := range graph {
		if !node.Update.Exact() {
			continue
		}
		ids, branching := graph.component(id)
		if branching && mergeFields(graph, ids) {
			continue
		}
		for _, member := range ids {
			delete(graph, member)
		}
	}
}

func compatibleUpdates(u, v *Update) bool {
	if u == nil || v == nil {
		return u == v
	}
	return u.Mode == v.Mode && (u.Exact() || u.Fields[0] == v.Fields[0])
}

// Every member needs the same snapshot, even if suspended in a helper
// that only reads some fields. A returning method can participate if the
// group contains an assignment or a verified independent update.
func mergeFields(graph Graph, ids []uint16) bool {
	var union Update
	for _, id := range ids {
		u := graph[id].Update
		union.seeded = union.seeded || u.seeded
		for _, field := range u.Fields[:u.Count] {
			f := union.trackField(field.Path)
			switch {
			case f == nil || f.Kind != 0 && f.Kind != field.Kind:
				return false
			case f.Kind == 0:
				*f = field
			case f.Effect != field.Effect:
				f.Effect = Effect{}
			}
		}
	}
	// Put all exact fields first, with the effect columns following.
	for j, field := range union.Fields[:union.Count] {
		if field.Effect.Mode == None {
			union.Fields[union.Keys], union.Fields[j] = field, union.Fields[union.Keys]
			union.Keys++
		}
	}
	if union.Keys > MaxFields || union.Count-union.Keys > MaxFields || !union.seeded && !union.Mixed() {
		return false
	}
	for _, id := range ids {
		graph[id].Update.bindFields(&union)
	}
	return true
}

func (u *Update) fieldIndex(path Path) uint8 {
	for j := range u.Count {
		if u.Fields[j].Path == path {
			return j
		}
	}
	return u.Count
}

func (u *Update) trackField(path Path) *Field {
	if j := u.fieldIndex(path); j < u.Count {
		return &u.Fields[j]
	}
	if u.Count == uint8(len(u.Fields)) {
		return nil
	}
	cell := &u.Fields[u.Count]
	cell.Path = path
	u.Count++
	return cell
}

// One ordinary read or assignment anywhere in the graph puts the path
// back into the key, including mixed-width accesses.
func (u *Update) trackStore(pc int, target *Field, op operation, first bool) {
	pc += op.last
	// x = x + x matches both operand orders. Neither operand is independent.
	if _, duplicate := u.stores[pc]; duplicate || !first && target.Effect != op.Effect {
		target.Effect = Effect{}
		return
	}
	target.Effect = op.Effect
	if u.stores == nil {
		u.stores = make(map[int]store)
	}
	u.stores[pc] = store{u.fieldIndex(target.Path), op.op, op.operand}
}

// Store bindings use the same column numbers throughout the group.
// Stores to exact fields no longer need an effect log.
func (u *Update) bindFields(group *Update) {
	for pc, s := range u.stores {
		j := group.fieldIndex(u.Fields[s.column].Path)
		if j < group.Keys {
			delete(u.stores, pc)
			continue
		}
		s.column = j - group.Keys
		u.stores[pc] = s
	}
	if len(u.stores) == 0 {
		u.stores = nil
	}
	u.Fields, u.Count, u.Keys = group.Fields, group.Count, group.Keys
}
