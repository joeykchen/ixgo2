package main

import (
	"fmt"
	"go/token"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/types/typeutil"
)

type recordField struct {
	name       string
	goType     types.Type
	scriptType string
	slot       slotType
}

type recordBinding struct {
	entry  string
	name   string
	goType types.Type
	fields []recordField
}

func (r recordBinding) pointer() bool { return strings.HasPrefix(r.entry, "*") }

func (r recordBinding) goExpr(pkgAlias string) string {
	if r.pointer() {
		return "*" + pkgAlias + "." + r.name
	}
	return pkgAlias + "." + r.name
}

func (o *groupEmitter) recordFields(key string, unaliased types.Type) ([]recordField, error) {
	if named, ok := unaliased.(*types.Named); ok && named.TypeParams().Len() != 0 {
		return nil, fmt.Errorf("%s: expected a non-generic struct", key)
	}
	st, ok := unaliased.Underlying().(*types.Struct)
	if !ok {
		return nil, fmt.Errorf("%s: expected a non-generic struct", key)
	}
	fields := make([]recordField, st.NumFields())
	for i := range st.NumFields() {
		f := st.Field(i)
		if !f.Exported() || f.Embedded() {
			return nil, fmt.Errorf("%s.%s: records require exported non-embedded fields", key, f.Name())
		}
		resolved, slot := o.resolve(f.Type())
		if slot.basic == nil {
			return nil, fmt.Errorf("%s.%s: unsupported record field type %s", key, f.Name(), f.Type())
		}
		scriptType := slot.name
		if slot.converts(resolved) {
			local := types.TypeString(resolved, types.RelativeTo(o.pkg))
			if o.group.Scalars[local] != "" {
				scriptType = local
			}
		}
		fields[i] = recordField{
			name:       f.Name(),
			goType:     resolved,
			scriptType: scriptType,
			slot:       slot,
		}
	}
	return fields, nil
}

func (o *groupEmitter) emitRecords() error {
	pkg := o.pkg
	for _, entry := range o.group.Records {
		name := strings.TrimPrefix(entry, "*")
		if !validPackageName(name) || reservedName(name) {
			return fmt.Errorf("%s: invalid record type %q", pkg.Path(), entry)
		}
		key := pkg.Path() + "." + name
		if o.g.isBuiltin(pkg, name) {
			return fmt.Errorf("%s: already provided by ixgo2", key)
		}
		obj, err := receiverType(pkg, name)
		if err != nil {
			return err
		}
		unaliased := types.Unalias(obj.Type())
		fields, err := o.recordFields(key, unaliased)
		if err != nil {
			return err
		}
		rec := recordBinding{entry: entry, name: name, goType: unaliased, fields: fields}
		if err := o.registerRecord(rec); err != nil {
			return err
		}
	}
	return nil
}

func (o *groupEmitter) emitAutoRecords() error {
	if !o.group.Auto {
		return nil
	}
	pkg := o.pkg
	// Discover only flat records used in complete supported signatures.
	// Preserve declaration order while accumulating uses by unaliased type.
	type candidate struct {
		recordBinding
		valueParam, pointerParam, returned bool
	}
	var order []*candidate
	var byType typeutil.Map
	reserved := make(map[string]bool)
	for _, handle := range o.group.Handles {
		reserved[strings.TrimPrefix(handle, "*")] = true
	}
	for name, obj := range o.group.Objects {
		reserved[obj.scriptType(name)] = true
	}
	for _, name := range pkg.Scope().Names() {
		obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() || reserved[name] || reservedName(name) || !o.autoCandidate(name) || slices.Contains(o.group.Aliases, name) {
			continue
		}
		t := types.Unalias(obj.Type())
		if _, exists := o.g.values[t]; exists {
			continue
		}
		if _, exists := o.g.records[t]; exists || byType.At(t) != nil || o.recordValueResult(t) != nil {
			continue
		}
		fields, err := o.recordFields(pkg.Path()+"."+name, t)
		if err != nil || len(fields) == 0 {
			continue
		}
		c := &candidate{recordBinding: recordBinding{entry: name, name: name, goType: t, fields: fields}}
		order = append(order, c)
		byType.Set(t, c)
	}
	if len(order) == 0 {
		return nil
	}
	inspectSig := func(sig *types.Signature) {
		// Commit uses only after the entire signature has been accepted.
		var uses []*bool
		for v := range sig.Params().Variables() {
			base, ptr := parameterBase(v.Type())
			if c, ok := byType.At(base).(*candidate); ok {
				if ptr {
					uses = append(uses, &c.pointerParam)
				} else {
					uses = append(uses, &c.valueParam)
				}
			} else if !o.supportsParam(v.Type()) {
				return
			}
		}
		for v := range sig.Results().Variables() {
			if c, ok := byType.At(v.Type()).(*candidate); ok {
				uses = append(uses, &c.returned)
			} else if !o.supportsResult(v.Type()) {
				return
			}
		}
		for _, used := range uses {
			*used = true
		}
	}

	for _, name := range o.group.Names {
		if !o.explicitNames[name] && !o.autoCandidate(name) {
			continue
		}
		fn, ok := pkg.Scope().Lookup(name).(*types.Func)
		if !ok || !fn.Exported() || fn.Signature().TypeParams().Len() != 0 || entryClass(fn) != "" {
			continue
		}
		if _, marked := o.group.Effects[name]; marked {
			continue
		}
		inspectSig(fn.Signature())
	}
	for _, r := range o.receivers {
		if _, external := o.group.Objects[r.name]; !external {
			continue
		}
		for _, method := range r.methods {
			if method == "XgoNative" || method == "XgoAttach" {
				continue
			}
			sel := r.set.Lookup(nil, method)
			if sel == nil || !sel.Obj().Exported() {
				continue
			}
			inspectSig(sel.Type().(*types.Signature))
		}
	}

	for _, c := range order {
		if !c.valueParam && !c.pointerParam && !c.returned {
			continue
		}
		if c.pointerParam && !c.valueParam {
			c.entry = "*" + c.name
		}
		if err := o.registerRecord(c.recordBinding); err != nil {
			return err
		}
	}
	return nil
}

func (o *groupEmitter) registerRecord(rec recordBinding) error {
	if _, err := o.ensureStub(); err != nil {
		return err
	}
	if err := o.g.claim(symbolKey(o.pkg, rec.name)); err != nil {
		return fmt.Errorf("%s: duplicate record type %q", o.pkg.Path(), rec.name)
	}
	if o.stub.hasType(rec.name) {
		return fmt.Errorf("%s: duplicate script type %s", o.pkg.Path(), rec.name)
	}
	param := rec.goType
	if rec.pointer() {
		param = types.NewPointer(param)
	}
	if prev := o.recordMatch(param); prev != nil {
		return fmt.Errorf("%s: record %s already bound as %s, use aliases", o.pkg.Path(), rec.entry, prev.entry)
	}
	o.records.Set(param, &rec)
	// Cross-package aliases must refer to the original declaration.
	if o.g.records == nil {
		o.g.records = make(map[types.Type]recordEntry)
	}
	o.g.records[rec.goType] = recordEntry{pkg: o.pkg, name: rec.name}

	o.stub.objects = true
	o.stub.decls[rec.name] = token.TYPE
	fmt.Fprintf(o.stub, "\ntype %s struct {\n", rec.name)
	for _, f := range rec.fields {
		fmt.Fprintf(o.stub, "\t%s %s\n", f.name, f.scriptType)
	}
	fmt.Fprintln(o.stub, "}")

	sym := "XgoRecord" + rec.name
	key, err := o.g.claimGenerated(o.pkg, sym)
	if err != nil {
		return err
	}
	slots := make([]string, len(rec.fields))
	pass := make([]string, len(rec.fields))
	assigns := make([]string, len(rec.fields))
	for i, f := range rec.fields {
		slots[i] = f.slot.name
		pass[i] = "v." + f.name
		read := f.slot.read(i)
		if f.slot.converts(f.goType) {
			conv := types.TypeString(f.goType, o.g.importAlias)
			if mapped, ok := o.g.scalars[types.Unalias(f.goType)]; ok && mapped.pkg != o.pkg {
				conv = o.g.importAlias(mapped.pkg) + "." + mapped.name
			}
			read = conv + "(" + read + ")"
		}
		assigns[i] = f.name + ":" + read
	}
	prefix, guard := "", ""
	if rec.pointer() {
		prefix, guard = "&", "if v==nil{return nil};"
	}
	fmt.Fprintf(o.stub, "\nfunc (v %s) XgoNative() any { %sreturn %s(%s) }", rec.entry, guard, sym, strings.Join(pass, ","))
	fmt.Fprintf(&o.g.calls, "%q:ixgo2.HostFunc[func(%s) any](func(f ixgo2.CallFrame){ f.SetAny(0, %s%s.%s{%s}) }),\n",
		key, strings.Join(slots, ","), prefix, o.g.importAlias(o.pkg), rec.name, strings.Join(assigns, ","))
	return nil
}

func (o *groupEmitter) recordMatch(t types.Type) *recordBinding {
	rec, _ := o.records.At(t).(*recordBinding)
	return rec
}

// A *T grant takes a pointer but still unpacks T results by value.
func (o *groupEmitter) recordValueResult(t types.Type) *recordBinding {
	if _, ok := t.Underlying().(*types.Struct); !ok || o.records.Len() == 0 {
		return nil
	}
	if rec := o.recordMatch(t); rec != nil {
		return rec
	}
	return o.recordMatch(types.NewPointer(t))
}
