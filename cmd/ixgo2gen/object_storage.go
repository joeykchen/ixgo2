package main

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type storagePlan struct {
	*objectStorage
	views map[string][]string // native project fields grouped by service interface
}

func (stub *scriptPackage) addHandle(name, embed string) {
	if stub.handles == nil {
		stub.handles = make(map[string]*ixgo2.NativeHandle)
	}
	stub.handles[name] = &ixgo2.NativeHandle{Embed: embed}
}

func (stub *scriptPackage) plainHandle(name string) bool {
	return stub.handles[name] != nil && stub.storage[name] == nil
}

// Reserve the type before emitting any methods or pointer result wrappers.
// This also prevents a later sources group from redeclaring the receiver.
func (o *groupEmitter) declareStorage(receiver string, obj objectBinding) error {
	if obj.Value {
		return fmt.Errorf("cannot configure storage for a value object")
	}
	stub := o.stub
	name := scriptType(obj, receiver)
	if stub.decls[name] != token.ILLEGAL {
		return fmt.Errorf("duplicate script type %s", name)
	}
	if stub.storage == nil {
		stub.storage = make(map[string]*storagePlan)
	}
	s := &storagePlan{objectStorage: obj.Storage}
	if c := o.classes; c != nil && receiver == c.root {
		s.views = c.views
	}
	stub.storage[name] = s
	stub.addHandle(name, s.Embed)
	stub.objects = true
	stub.decls[name] = token.TYPE
	return nil
}

// Resolve references after every group has contributed its receivers and
// adapters. An empty storage block describes a view with no public setter.
func (g *generator) emitStorage(pkg string, stub *scriptPackage) error {
	for _, name := range slices.Sorted(maps.Keys(stub.storage)) {
		s := stub.storage[name]
		if err := s.emit(g, pkg, stub, name); err != nil {
			return fmt.Errorf("%s.%s: storage: %w", pkg, name, err)
		}
	}
	return nil
}

func (s *storagePlan) attached() bool {
	return s.Init != "" || len(s.Shared) != 0 || len(s.Attach) != 0
}

func (s *storagePlan) emit(g *generator, pkg string, stub *scriptPackage, name string) error {
	if init := s.Init; init != "" {
		known := stub.decls[init] == token.FUNC || stub.decls[init] == token.ILLEGAL && g.seen[pkg+"."+init]
		if !validPackageName(init) || reservedName(init) || init == "p" || init == "init" || !known {
			return fmt.Errorf("invalid initializer %q", init)
		}
	}
	// Only simple handle holders can be copied into the owner. Bypassing
	// another object's own initializer or identity table would be unsafe.
	checkTarget := func(typ string) error {
		if view := stub.storage[typ]; view != nil && !view.attached() && view.Embed == "" ||
			stub.plainHandle(typ) && !stub.wrapped[typ] {
			return nil
		}
		return fmt.Errorf("expected a generated handle type, got %q", typ)
	}
	claim := func(field string) error {
		if !validPackageName(field) {
			return fmt.Errorf("invalid field %q", field)
		}
		return g.claim(methodKey(pkg, name, field))
	}
	for _, field := range []string{"native", "XgoNative", "XgoAttach"} {
		if err := claim(field); err != nil {
			return err
		}
	}
	h := stub.handles[name]
	h.Access, h.Init = ixgo2.ManagedHandle, s.Init
	if s.Embed != "" {
		if err := checkTarget(s.Embed); err != nil {
			return err
		}
		if err := claim(s.Embed); err != nil {
			return err
		}
	}
	shared := slices.Sorted(maps.Keys(s.Shared))
	for _, field := range shared {
		typ := s.Shared[field]
		if err := checkTarget(typ); err != nil {
			return err
		}
		if err := claim(field); err != nil {
			return err
		}
		f := ixgo2.NativeField{Name: field, Type: typ}
		if len(s.views[typ]) > 1 {
			f.View = viewBinding(field)
		}
		h.Fields = append(h.Fields, f)
	}
	for _, field := range s.Attach {
		if err := claim(field.Name); err != nil {
			return err
		}
		typ, ok := types.Universe.Lookup(field.Type).(*types.TypeName)
		if !ok || describeSlot(typ.Type()).basic == nil {
			return fmt.Errorf("expected scalar attach field, got %q", field.Type)
		}
		h.Fields = append(h.Fields, ixgo2.NativeField{Name: field.Name, Type: field.Type})
	}
	return nil
}

// A projected method is declared only once. Both its concrete receiver
// and the selected interface use the signature of the same host adapter.
type scriptMethod struct {
	inputs                                   []string
	callbacks                                []*scriptCallback
	signature, fallback                      string
	handle                                   *ixgo2.NativeHandle
	name, prefix, unwrap, result, projection string
}

func (m *scriptMethod) bind() {
	h, iface := m.handle, m.projection
	for i := range h.Methods {
		set := &h.Methods[i]
		if set.Prefix == m.prefix && set.Interface == iface && set.Unwrap == m.unwrap &&
			set.Result == m.result && slices.Equal(set.Inputs, m.inputs) {
			set.Names = append(set.Names, m.name)
			return
		}
	}
	h.Methods = append(h.Methods, ixgo2.NativeMethodSet{
		Prefix: m.prefix, Interface: iface, Unwrap: m.unwrap, Result: m.result,
		Inputs: m.inputs, Names: []string{m.name},
	})
}

func writeHandle(src *bytes.Buffer, h *ixgo2.NativeHandle) {
	fmt.Fprint(src, "ixgo2.NativeHandle{")
	switch h.Access {
	case ixgo2.OptionalHandle:
		fmt.Fprint(src, "Access:ixgo2.OptionalHandle,")
	case ixgo2.ManagedHandle:
		fmt.Fprint(src, "Access:ixgo2.ManagedHandle,")
	}
	if h.Init != "" {
		fmt.Fprintf(src, "Init:%q,", h.Init)
	}
	if h.Embed != "" {
		fmt.Fprintf(src, "Embed:%q,", h.Embed)
	}
	if len(h.Fields) != 0 {
		fmt.Fprint(src, "Fields:[]ixgo2.NativeField{")
		for _, f := range h.Fields {
			fmt.Fprintf(src, "{Name:%q,Type:%q,", f.Name, f.Type)
			if f.View != "" {
				fmt.Fprintf(src, "View:%q,", f.View)
			}
			fmt.Fprint(src, "},")
		}
		fmt.Fprint(src, "},")
	}
	if len(h.Methods) == 0 {
		return
	}
	fmt.Fprintln(src, "Methods:[]ixgo2.NativeMethodSet{")
	for _, set := range h.Methods {
		fmt.Fprintf(src, "{Prefix:%q,", set.Prefix)
		if set.Interface != "" {
			fmt.Fprintf(src, "Interface:%q,", set.Interface)
		}
		if set.Unwrap != "" {
			fmt.Fprintf(src, "Unwrap:%q,", set.Unwrap)
		}
		if set.Result != "" {
			fmt.Fprintf(src, "Result:%q,", set.Result)
		}
		if len(set.Inputs) > 0 {
			fmt.Fprintf(src, "Inputs:%#v,", set.Inputs)
		}
		fmt.Fprint(src, "Names:[]string{")
		for i, name := range set.Names {
			if len(set.Names) > 6 && i%6 == 0 {
				fmt.Fprintln(src)
			}
			fmt.Fprintf(src, "%q,", name)
		}
		if len(set.Names) > 6 {
			fmt.Fprintln(src)
		}
		fmt.Fprintln(src, "}},")
	}
	fmt.Fprint(src, "},")
}
