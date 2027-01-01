package engine

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// The root has index zero. A child names its one-based field in breadth-first
// order. A record array stores only the zero layout of a single element.
type ImageRecord []bytecode.RecordEntry[Kind]

func (s *RecordShape) SaveImage() (ImageRecord, error) {
	if s == nil || s.Slots < 0 || s.Slots > MaxSlots {
		return nil, fmt.Errorf("ixgo2: invalid record shape")
	}
	rows, err := saveRecord(s.Zero)
	if err != nil {
		return nil, err
	}
	_, total, err := rows.layout()
	if err != nil || total != s.Slots {
		return nil, fmt.Errorf("ixgo2: wrong record slot count")
	}
	return rows, nil
}

func saveRecord(root Fields) (ImageRecord, error) {
	var rows ImageRecord
	queue := make([]Fields, 1, 4)
	queue[0] = root
	base := 0
	for j := 0; j < len(queue); j++ {
		slots := queue[j]
		if len(slots) >= math.MaxUint16 || len(slots) > MaxSlots-base {
			return nil, fmt.Errorf("ixgo2: invalid record size")
		}
		if j == 0 {
			// Leading zero slots count towards field indices but need no rows.
			for base < len(root) && root[base] == (Slot{}) {
				base++
			}
			if base == len(root) {
				return ImageRecord{{Width: base}}, nil
			}
			slots = root[base:]
			// Reserve a row for the root and each direct child, even empty ones.
			n := 1
			for i := range slots {
				if slots[i].X != nil {
					n++
				}
			}
			rows = make(ImageRecord, 1, n)
			rows[0].Width = len(root)
		}
		for i := range slots {
			if slots[i] == (Slot{}) {
				continue
			}
			v := slots[i]
			obj := v.X
			v.X = nil
			if v != (Slot{}) {
				return nil, fmt.Errorf("ixgo2: nonzero record field")
			}
			row := bytecode.RecordEntry[Kind]{Index: base + i + 1}
			child, ok := obj.(Fields)
			if !ok {
				var err error
				row.Array, child, err = imageArrayKind(obj, Void)
				if err != nil {
					return nil, err
				}
			}
			row.Width = len(child)
			rows = append(rows, row)
			if len(child) > 0 {
				queue = append(queue, child)
			}
		}
		base += len(slots)
	}
	return rows, nil
}

// Distinguish allocated template fields from the logical slot count after
// expanding all arrays. Enforce both bounds before building the template.
func (rows ImageRecord) layout() (int, int, error) {
	if len(rows) == 0 || rows[0].Index != 0 || rows[0].Array != 0 {
		return 0, 0, fmt.Errorf("ixgo2: invalid record root")
	}
	type span struct{ end, count int }
	parents := make([]span, 0, len(rows))
	size, slots, last := 0, 0, -1
	for _, row := range rows {
		if row.Index <= last || row.Index > size || row.Width < 0 || row.Width >= math.MaxUint16 {
			return 0, 0, fmt.Errorf("ixgo2: invalid record shape")
		}
		last = row.Index
		copies := 1
		if row.Index != 0 {
			for parents[0].end < row.Index {
				parents = parents[1:]
			}
			copies = parents[0].count
		}
		if k := row.Array; k != 0 {
			if !k.validArray() || !k.RecordArray() && row.Width != 0 || k.ArrayLen() > (MaxSlots-slots)/copies {
				return 0, 0, fmt.Errorf("ixgo2: invalid record array")
			}
			copies *= k.ArrayLen()
			slots += copies
		}
		if row.Width > 0 {
			if copies == 0 || row.Width > (MaxSlots-slots)/copies {
				return 0, 0, fmt.Errorf("ixgo2: invalid record size")
			}
			slots += row.Width * copies
			size += row.Width
			parents = append(parents, span{size, copies})
		}
	}
	return size, slots, nil
}

func (rows ImageRecord) Restore() (*RecordShape, error) {
	size, slots, err := rows.layout()
	if err != nil {
		return nil, err
	}
	storage := make(Fields, size)
	width := rows[0].Width
	shape := &RecordShape{Zero: storage[:width:width], Slots: slots}
	// Fill descendants first. A nested array copies its child slot by
	// value, so the child template must be complete before its parent.
	end := size
	for j := len(rows) - 1; j > 0; j-- {
		row := rows[j]
		next := end - row.Width
		child := storage[next:end:end]
		if row.Array.ArrayElem() == ArrayKind && row.Array.ArrayLen() > 0 && !child.HoldsArray() {
			return nil, fmt.Errorf("ixgo2: invalid nested array")
		}
		k := row.Array
		if k == Void {
			k = Structure
		}
		storage[row.Index-1] = k.templateSlot(&RecordShape{Zero: child})
		end = next
	}
	return shape, nil
}

// Entry selection can renumber methods. Save each distinct receiver
// template once, in stable declaration order independent of function IDs.
func groupCopyMethods(plan *bytecode.ClassPlan) []int {
	if plan == nil || plan.Root.TypeID == 0 {
		return nil
	}
	var ids []int
	seen := make(map[int]bool)
	for _, g := range plan.Groups {
		fields := plan.Works[g.Work].Fields
		for j := range fields {
			if id := fields[j].Copy; id != 0 && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (img *ProgramImage) restoreGroupZeros() (map[int]any, error) {
	if img.GroupShapes == nil {
		return nil, nil
	}
	methods := groupCopyMethods(img.Classes)
	if len(methods) == 0 || len(methods) != len(img.GroupShapes) {
		return nil, fmt.Errorf("ixgo2: invalid group layouts")
	}
	zeros := make(map[int]any)
	for j, rows := range img.GroupShapes {
		if rows == nil {
			continue
		}
		shape, err := rows.Restore()
		if err != nil || len(shape.Zero) != 1 || !containsArray(shape.Zero[0]) {
			return nil, fmt.Errorf("ixgo2: invalid group layout %d", j)
		}
		zeros[methods[j]] = shape.Zero[0].X
	}
	return zeros, nil
}

// Globals and boxed dynamic values must agree on whether a layout is
// required. A record array carries its element layout even when empty.
func (rows ImageRecord) restoreShape(k Kind) (*RecordShape, error) {
	if k.IsArray() && !k.validArray() || (k == Structure || k.RecordArray()) != (rows != nil) {
		return nil, fmt.Errorf("ixgo2: invalid aggregate layout")
	}
	if rows == nil {
		return nil, nil
	}
	shape, err := rows.Restore()
	if err != nil {
		return nil, err
	}
	if k.RecordArray() && !shape.validArray(k) {
		return nil, fmt.Errorf("ixgo2: invalid array element shape")
	}
	return shape, nil
}

// Each slot has one immutable zero template, independent of public names.
type ImageAggregate struct {
	Index  Reg
	Kind   Kind
	Record ImageRecord
}

// The storage table accepts pointers for GC operations, but an image
// template must be a non-nil slice, including for a zero-length array.
func arrayTemplate(data any) (Kind, int) {
	if ops := storedArray(data); ops != nil {
		if n, ok := ops.Length(data); ok && n < int(arrayBase) {
			return ops.Slice.Sequence().Elem, n
		}
	}
	return Void, 0
}

// A record field stores only its backing slice. An optional comparison
// layout disambiguates empty arrays and shared storage representations.
func imageArrayKind(zero any, declared Kind) (Kind, Fields, error) {
	elem, n := arrayTemplate(zero)
	var child Fields
	switch elem {
	case Void:
		return Void, nil, fmt.Errorf("ixgo2: invalid array template")
	case Structure:
		// []Slot backs references, records and nested arrays.
		elem = PointerKind
		if n == 0 {
			if declared.SlotArray() {
				elem = declared.ArrayElem()
			}
		} else {
			first := zero.([]Slot)[0]
			switch x := first.X.(type) {
			case nil:
				if declared.ArrayElem() == ReferenceKind {
					elem = ReferenceKind
				}
			case Fields:
				elem, child = Structure, x
			default:
				if k, _ := arrayTemplate(x); k == Void {
					return Void, nil, fmt.Errorf("ixgo2: invalid array element")
				}
				elem, child = ArrayKind, Fields{first}
			}
		}
	case AnyKind:
		// An undeclared []any template has the canonical image kind Callable.
		elem = Callable
		if declared.ArrayElem().IsInterface() {
			elem = declared.ArrayElem()
		}
	}
	k := ArrayOf(elem, int64(n))
	if !k.validArray() || declared != Void && declared != k {
		return Void, nil, fmt.Errorf("ixgo2: invalid array layout")
	}
	return k, child, nil
}

func (img *ProgramImage) saveAggregates(p *Program) error {
	if len(p.code.Aggregates) == 0 {
		return nil
	}
	img.Aggregates = make([]ImageAggregate, 0, len(p.code.Aggregates))
	for _, t := range p.code.Aggregates {
		v := ImageAggregate{Index: t.Index, Kind: t.Kind}
		if t.shape != nil {
			var err error
			if v.Kind.IsArray() && v.Kind.ArrayLen() == 0 {
				// A zero-length array never needs an element payload.
				v.Record, err = saveRecord(nil)
			} else {
				v.Record, err = t.shape.SaveImage()
			}
			if err != nil {
				return err
			}
		}
		img.Aggregates = append(img.Aggregates, v)
	}
	// A later REPL import can precede older slots. Avoid allocating a swapper for ordered rows.
	less := func(i, j int) bool { return img.Aggregates[i].Index < img.Aggregates[j].Index }
	if !sort.SliceIsSorted(img.Aggregates, less) {
		sort.Slice(img.Aggregates, less)
	}
	return nil
}

func (img *ProgramImage) restoreGlobals(p *Program) error {
	n := min(len(img.Aggregates), p.code.GlobalCount)
	p.code.Aggregates = make([]globalTemplate, 0, n)
	bySlot := make(map[Reg]Reg, n)
	last := -1
	for j, v := range img.Aggregates {
		if int(v.Index) <= last || int(v.Index) >= p.code.GlobalCount {
			return fmt.Errorf("ixgo2: invalid aggregate global %d", v.Index)
		}
		last = int(v.Index)
		k := v.Kind
		if k != Structure && !k.IsArray() {
			return fmt.Errorf("ixgo2: invalid aggregate kind for global %d", v.Index)
		}
		shape, err := v.Record.restoreShape(k)
		if err != nil {
			return err
		}
		p.code.AddAggregate(v.Index, k, shape)
		bySlot[v.Index] = Reg(j) // Strict slot order guarantees j <= int(v.Index).
	}
	for name, g := range p.code.Globals {
		i, ok := bySlot[g.Index]
		if ok != (g.Kind == Structure || g.Kind.IsArray()) || ok && p.code.Aggregates[i].Kind != g.Kind {
			return fmt.Errorf("ixgo2: invalid aggregate layout for %s", name)
		}
	}
	return img.restoreEmbedded(p, bySlot)
}

type ImageEmbed struct {
	Index Reg
	Kind  Kind
	Data  string
	Files []bytecode.Entry[string]
}

// Only file contents are stored. Directory indexes are derived on load.
func (img *ProgramImage) saveEmbedded(p *Program) {
	for _, e := range p.code.Embedded {
		row := ImageEmbed{Index: e.Target.Index, Kind: e.Target.Kind, Data: e.Data}
		if e.Tree != nil {
			row.Files = bytecode.Entries(e.Tree.Files)
		}
		img.Embedded = append(img.Embedded, row)
	}
	slices.SortFunc(img.Embedded, func(a, b ImageEmbed) int { return cmp.Compare(a.Index, b.Index) })
}

func (img *ProgramImage) restoreEmbedded(p *Program, bySlot map[Reg]Reg) error {
	if len(img.Embedded) == 0 {
		return nil
	}
	// Imported globals may have no public name. Validate their storage against
	// the aggregate layouts as well as any published names.
	kinds := map[Reg]Kind{}
	last := -1
	for _, row := range img.Embedded {
		idx := row.Index
		var t globalTemplate
		if j, ok := bySlot[idx]; ok {
			t = p.code.Aggregates[j]
		}
		if int(idx) <= last || int(idx) >= p.code.GlobalCount || t.Kind.IsArray() {
			return fmt.Errorf("ixgo2: invalid embedded global %d", idx)
		}
		last = int(idx)
		kinds[idx] = row.Kind
		e := EmbeddedFile{Target: Variable{idx, row.Kind}, Data: row.Data}
		switch row.Kind {
		case Text, ByteSlice:
			if t.shape != nil || len(row.Files) != 0 {
				return fmt.Errorf("ixgo2: invalid embedded scalar %d", idx)
			}
		case Structure:
			if t.shape == nil || len(t.shape.Zero) != 1 || t.shape.Zero[0].X != nil || row.Data != "" || len(row.Files) == 0 {
				return fmt.Errorf("ixgo2: invalid embedded FS %d", idx)
			}
			tree, err := row.restoreTree()
			if err != nil {
				return err
			}
			e.Tree = tree
		default:
			return fmt.Errorf("ixgo2: invalid embedded kind %d", row.Kind)
		}
		p.code.Embedded = append(p.code.Embedded, e)
	}
	for name, v := range p.code.Globals {
		if k, ok := kinds[v.Index]; ok && k != v.Kind {
			return fmt.Errorf("ixgo2: incompatible embedded global %s", name)
		}
	}
	return nil
}

func (row ImageEmbed) restoreTree() (*storage.EmbeddedFS, error) {
	files, err := bytecode.EmbeddedFiles(row.Files)
	if err != nil {
		return nil, err
	}
	tree := storage.NewEmbeddedFS(files)
	for path := range files {
		if tree.IsDir(path) {
			return nil, fmt.Errorf("ixgo2: embedded file is a directory %q", path)
		}
	}
	return tree, nil
}
