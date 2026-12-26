package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
)

// Storage belongs to the script type, which several host receivers can
// share. Embed promotes a handle and its methods. Shared fields hold the
// same handle under other script types. Attach parameters are positional.
type objectStorage struct {
	views  map[string][]string // native project fields grouped by service interface
	Embed  string              `json:"embed,omitempty"`
	Init   string              `json:"init,omitempty"`
	Shared map[string]string   `json:"shared,omitempty"`
	Attach []attachField       `json:"attach,omitempty"`
}

type attachField struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Reserve the type before emitting any methods or pointer result wrappers.
// This also prevents a later sources group from redeclaring the receiver.
func (o *groupEmitter) declareStorage(name string, obj objectBinding) error {
	if obj.Value {
		return fmt.Errorf("cannot configure storage for a value object")
	}
	stub := o.stub
	if stub.decls[name] != token.ILLEGAL {
		return fmt.Errorf("duplicate script type %s", name)
	}
	if stub.storage == nil {
		stub.storage = make(map[string]*objectStorage)
	}
	stub.storage[name] = obj.Storage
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

func (s *objectStorage) attached() bool {
	return s.Init != "" || len(s.Shared) != 0 || len(s.Attach) != 0
}

func (s *objectStorage) emit(g *generator, pkg string, stub *scriptPackage, name string) error {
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
			slices.Contains(stub.accessors, typ) && !stub.wrapped[typ] {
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
	fmt.Fprintf(stub, "\ntype %s struct {\n", name)
	if s.Embed == "" {
		fmt.Fprintln(stub, "native any")
	} else {
		if err := checkTarget(s.Embed); err != nil {
			return err
		}
		if err := claim(s.Embed); err != nil {
			return err
		}
		fmt.Fprintln(stub, s.Embed)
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
		fmt.Fprintln(stub, field, typ)
	}
	for _, field := range s.Attach {
		if err := claim(field.Name); err != nil {
			return err
		}
		typ, ok := types.Universe.Lookup(field.Type).(*types.TypeName)
		if !ok || describeSlot(typ.Type()).basic == nil {
			return fmt.Errorf("expected scalar attach field, got %q", field.Type)
		}
		fmt.Fprintln(stub, field.Name, field.Type)
	}
	fmt.Fprintf(stub, "}\nfunc (p *%s) XgoNative() any {\n", name)
	if s.Init != "" {
		fmt.Fprintf(stub, "if p.native == nil { p.XgoAttach(%s()", s.Init)
		for _, field := range s.Attach {
			fmt.Fprintf(stub, ",p.%s", field.Name)
		}
		fmt.Fprintln(stub, ") }")
	}
	fmt.Fprintln(stub, "return p.native }")
	if s.attached() {
		fmt.Fprintf(stub, "func (p *%s) XgoAttach(v any", name)
		for i, field := range s.Attach {
			fmt.Fprintf(stub, ",a%d %s", i, field.Type)
		}
		fmt.Fprintln(stub, ") { p.native=v")
		for _, field := range shared {
			if len(s.views[s.Shared[field]]) > 1 {
				fmt.Fprintf(stub, "p.%s.native=XgoView%s(v)\n", field, field)
			} else {
				fmt.Fprintf(stub, "p.%s.native=v\n", field)
			}
		}
		for i, field := range s.Attach {
			fmt.Fprintf(stub, "p.%s=a%d\n", field.Name, i)
		}
		fmt.Fprintln(stub, "}")
	}
	return nil
}
