package engine

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/goplus/ixgo2/internal/bytecode"
)

// The root has index zero. A child names its one-based field in breadth-first
// order. A record array stores only the zero layout of a single element.
type ImageRecord []RecordEntry
type RecordEntry struct {
	Index, Width int
	Array        Kind
}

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
	rows := ImageRecord{{Width: len(root)}}
	queue := []Fields{root}
	fields := 0
	for j := 0; j < len(queue); j++ {
		if len(queue[j]) >= math.MaxUint16 || len(queue[j]) > MaxSlots-fields {
			return nil, fmt.Errorf("ixgo2: invalid record size")
		}
		for _, v := range queue[j] {
			fields++
			obj := v.X
			v.X = nil
			if v != (Slot{}) || math.Signbit(v.F) {
				return nil, fmt.Errorf("ixgo2: nonzero record field")
			}
			if obj == nil {
				continue
			}
			row := RecordEntry{Index: fields}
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
		if row.Array.ArrayElem() == ArrayKind && row.Array.ArrayLen() > 0 && !child.holdsArray() {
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

// A record field stores only its backing slice. An optional comparison
// layout disambiguates empty arrays and shared storage representations.
func imageArrayKind(zero any, declared Kind) (Kind, Fields, error) {
	v := reflect.ValueOf(zero)
	if v.Kind() != reflect.Slice || v.IsNil() || v.Len() >= int(arrayBase) {
		return Void, nil, fmt.Errorf("ixgo2: invalid array template")
	}
	if a, ok := zero.([]Slot); ok {
		// A slot can hold either a zero reference, a record, or a nested
		// array. Keep the declared class if no nonempty element identifies it.
		if declared != Void && (!declared.SlotArray() || declared.ArrayLen() != len(a) || !declared.validArray()) {
			return Void, nil, fmt.Errorf("ixgo2: invalid slot array")
		}
		if len(a) == 0 && declared != Void {
			return declared, nil, nil
		}
		elem := PointerKind
		var child Fields
		if len(a) != 0 {
			switch x := a[0].X.(type) {
			case nil:
				if declared.ArrayElem() == ReferenceKind {
					elem = ReferenceKind
				}
			case Fields:
				elem, child = Structure, x
			default:
				if reflect.TypeOf(x).Kind() != reflect.Slice {
					return Void, nil, fmt.Errorf("ixgo2: invalid array element")
				}
				elem, child = ArrayKind, Fields{a[0]}
			}
		}
		k := ArrayOf(elem, int64(len(a)))
		if declared != Void && declared != k {
			return Void, nil, fmt.Errorf("ixgo2: invalid array layout")
		}
		return k, child, nil
	}
	for i, ops := range arrayTypes {
		if ops == nil || Kind(i) == Structure || ops.elem != v.Type().Elem() {
			continue
		}
		k := ArrayOf(Kind(i), int64(v.Len()))
		if (declared == Void || declared == k) && k.validArray() {
			return k, nil, nil
		}
	}
	return Void, nil, fmt.Errorf("ixgo2: invalid global array of %T", zero)
}

func (img *ProgramImage) saveAggregates(p *Program) error {
	if len(p.code.Aggregates) == 0 {
		return nil
	}
	img.Aggregates = make([]ImageAggregate, 0, len(p.code.Aggregates))
	for _, index := range slices.Sorted(maps.Keys(p.code.Aggregates)) {
		t := p.code.Aggregates[index]
		v := ImageAggregate{Index: index, Kind: t.Kind}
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
	return nil
}

func (img *ProgramImage) restoreAggregates(p *Program) error {
	last := -1
	for _, v := range img.Aggregates {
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
	}
	for name, g := range p.code.Globals {
		t, ok := p.code.Aggregates[g.Index]
		if ok != (g.Kind == Structure || g.Kind.IsArray()) || ok && t.Kind != g.Kind {
			return fmt.Errorf("ixgo2: invalid aggregate layout for %s", name)
		}
	}
	return nil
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
			row.Files = bytecode.Entries(e.Tree.files)
		}
		img.Embedded = append(img.Embedded, row)
	}
	slices.SortFunc(img.Embedded, func(a, b ImageEmbed) int { return cmp.Compare(a.Index, b.Index) })
}

func (img *ProgramImage) restoreEmbedded(p *Program) error {
	if len(img.Embedded) == 0 {
		return nil
	}
	// Imported globals may have no public name. Validate their storage against
	// the aggregate layouts as well as any published names.
	kinds := map[Reg]Kind{}
	last := -1
	for _, row := range img.Embedded {
		idx := row.Index
		if int(idx) <= last || int(idx) >= p.code.GlobalCount || p.code.Aggregates[idx].Kind.IsArray() {
			return fmt.Errorf("ixgo2: invalid embedded global %d", idx)
		}
		last = int(idx)
		kinds[idx] = row.Kind
		e := EmbeddedFile{Target: Variable{idx, row.Kind}, Data: row.Data}
		shape := p.code.Aggregates[idx].shape
		switch row.Kind {
		case Text, ByteSlice:
			if shape != nil || len(row.Files) != 0 {
				return fmt.Errorf("ixgo2: invalid embedded scalar %d", idx)
			}
		case Structure:
			if shape == nil || len(shape.Zero) != 1 || shape.Zero[0].X != nil || row.Data != "" || len(row.Files) == 0 {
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

func (row ImageEmbed) restoreTree() (*embeddedTree, error) {
	files := make(map[string]string, len(row.Files))
	prev := ""
	for _, v := range row.Files {
		if v.Key <= prev || v.Key == "." || !fs.ValidPath(v.Key) {
			return nil, fmt.Errorf("ixgo2: invalid embedded path %q", v.Key)
		}
		files[v.Key] = v.Value
		prev = v.Key
	}
	tree := NewEmbeddedTree(files)
	for path := range files {
		if tree.dirs[path] {
			return nil, fmt.Errorf("ixgo2: embedded file is a directory %q", path)
		}
	}
	return tree, nil
}

// Both host parameters and typed nils use exact pointer identity.
func pointerType(elem Kind) reflect.Type {
	if elem.IsScalar() || elem == AnyKind {
		return reflect.PointerTo(elem.NativeType())
	}
	return nil
}

func pointerKindOf(t reflect.Type) (Kind, error) {
	for k := Integer; k <= Complex128Kind; k++ {
		if t != nil && pointerType(k) == t {
			return k, nil
		}
	}
	return Void, fmt.Errorf("ixgo2: unsupported pointer type %v", t)
}

type ImagePointerArg struct {
	Arg  int
	Elem Kind
}

type imageStreamArg struct {
	Arg    int
	Method string
}

// Image positions are one-based. Signature zero belongs to the function itself.
func (v *FunctionImage) SaveInputs(f *Function) error {
	if f.SignatureID != 0 {
		v.Signatures = make([]int, len(f.Params)+1)
		v.Signatures[0] = f.SignatureID
	}
	for j, param := range f.inputs {
		switch {
		case param.Callback != 0:
			if v.Signatures == nil {
				v.Signatures = make([]int, len(f.Params)+1)
			}
			v.Signatures[j+1] = param.Callback
		case param.Pointer != nil:
			elem, err := pointerKindOf(param.Pointer)
			if err != nil {
				return err
			}
			v.Pointers = append(v.Pointers, ImagePointerArg{j + 1, elem})
		case param.Stream != nil:
			v.Streams = append(v.Streams, imageStreamArg{j + 1, param.Stream.name})
		}
	}
	return nil
}

func (v *FunctionImage) RestoreInputs(f *Function) error {
	if len(v.Signatures) > 0 {
		if len(v.Signatures) != len(f.Params)+1 || v.Signatures[0] < 0 {
			return fmt.Errorf("ixgo2: invalid signature table for %s", f.Name)
		}
		f.SignatureID = v.Signatures[0]
		for j, id := range v.Signatures[1:] {
			if id < 0 || (id != 0) != (f.Params[j] == Callable) {
				return fmt.Errorf("ixgo2: invalid callback argument %d for %s", j+1, f.Name)
			}
			if id != 0 {
				f.BindInput(j, ParamBinding{Callback: id})
			}
		}
	}
	prev := 0
	for _, a := range v.Pointers {
		typ := pointerType(a.Elem)
		if a.Arg <= prev || a.Arg > len(f.Params) || f.Params[a.Arg-1] != PointerKind || typ == nil {
			return fmt.Errorf("ixgo2: invalid pointer argument %d for %s", a.Arg, f.Name)
		}
		f.BindInput(a.Arg-1, ParamBinding{Pointer: typ})
		prev = a.Arg
	}
	prev = 0
	for _, a := range v.Streams {
		s := StreamMethods[a.Method]
		if a.Arg <= prev || a.Arg > len(f.Params) || f.Params[a.Arg-1] != InterfaceKind || s == nil {
			return fmt.Errorf("ixgo2: invalid stream argument %d for %s", a.Arg, f.Name)
		}
		f.BindInput(a.Arg-1, ParamBinding{Stream: s})
		prev = a.Arg
	}
	return nil
}

// The image field limit also applies to builds without memoization.
const MaxMemoArgs = 4

// A missing receiver and an empty struct require different cache keys.
type imageMemoReceiver struct{ Fields []Kind }

func (v *imageMemoReceiver) valid(f *Function) bool {
	if len(f.Params) == 0 || f.Params[0] != Structure || len(v.Fields) > MaxMemoArgs {
		return false
	}
	for _, k := range v.Fields {
		switch k.StorageKind() {
		case Integer, Floating, Boolean:
		default:
			return false
		}
	}
	return true
}

func (img *ProgramImage) restoreMemo(p *Program) error {
	active := false
	for j := range img.Functions {
		item := &img.Functions[j]
		active = active || item.Memo
		if r := item.MemoReceiver; r != nil {
			fn := p.code.Funcs[j]
			if !r.valid(fn) {
				return fmt.Errorf("ixgo2: invalid memo receiver for %s", fn.Name)
			}
			if p.code.MemoFields == nil {
				p.code.MemoFields = make(map[Reg][]Kind)
			}
			p.code.MemoFields[fn.ID] = append([]Kind{}, r.Fields...)
		}
	}
	if !active {
		return nil
	}
	if !MemoEnabled {
		return ErrMemoDisabled
	}
	// Reuse the compiler's purity and recursion checks only after all calls
	// have been linked. No cache entries or previous activation state survive.
	if !p.code.Tracing && !p.code.Finalizers {
		planMemo(p, func(id Reg) bool { return img.Functions[id].Memo })
	}
	for j, fn := range p.code.Funcs {
		if fn.Memo != img.Functions[j].Memo {
			return fmt.Errorf("ixgo2: invalid memo plan for %s", fn.Name)
		}
	}
	return nil
}
