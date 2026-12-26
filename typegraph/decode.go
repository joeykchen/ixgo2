package typegraph

import (
	"go/token"
	"go/types"
)

type decoder struct {
	Table
	pkgs     []*types.Package
	built    []types.Type
	visiting []bool
	depth    int
}

// Decode creates one independent type universe. Named types are declared
// before their definitions, so recursive pointers share the declaration.
func (t Table) Decode() (roots []types.Type, err error) {
	defer catch(&err)
	t.validate()
	d := decoder{Table: t, pkgs: make([]*types.Package, len(t.Packages)+1), built: make([]types.Type, len(t.Nodes)+1), visiting: make([]bool, len(t.Nodes)+1)}
	d.declare()
	for j := range t.Nodes {
		n := &t.Nodes[j]
		value := d.resolve(j + 1)
		if n.Kind != "named" {
			continue
		}
		name := value.(*types.Named)
		under := d.resolve(n.Elem)
		if _, ok := under.(*types.Named); ok {
			reject("invalid named underlying type")
		}
		name.SetUnderlying(under)
		for _, m := range d.methods(j + 1) {
			name.AddMethod(m)
		}
	}

	for _, v := range d.built {
		if i, ok := v.(*types.Interface); ok {
			i.Complete()
		}
	}
	out := make([]types.Type, len(t.Roots))
	for i, id := range t.Roots {
		if id != 0 {
			out[i] = d.resolve(id)
		}
	}
	return out, nil
}

func (d *decoder) declare() {
	paths := map[string]bool{}
	for j, p := range d.Packages {
		if paths[p.Path] {
			reject("duplicate package %q", p.Path)
		}
		paths[p.Path] = true
		d.pkgs[j+1] = types.NewPackage(p.Path, p.Name)
	}
	for j := range d.Nodes {
		n := &d.Nodes[j]
		if n.Kind != "named" {
			continue
		}
		p := d.pkg(n.Package)
		obj := types.NewTypeName(token.NoPos, p, n.Name, nil)
		d.built[j+1] = types.NewNamed(obj, nil, nil)
		if p != nil {
			scope := p.Scope()
			if n.Local {
				scope = types.NewScope(scope, token.NoPos, token.NoPos, "local")
			}
			if scope.Insert(obj) != nil {
				reject("duplicate declaration %q", n.Name)
			}
		}
	}
}

func (d *decoder) pkg(id int) *types.Package {
	if id < 0 || id >= len(d.pkgs) {
		reject("bad package reference %d", id)
	}
	return d.pkgs[id]
}

func (d *decoder) variable(f field) *types.Var {
	return types.NewVar(token.NoPos, d.pkg(f.Package), f.Name, d.resolve(f.Type))
}

func (d *decoder) tuple(fs []field) *types.Tuple {
	return types.NewTuple(d.variables(fs)...)
}

func (d *decoder) variables(fs []field) []*types.Var {
	vars := make([]*types.Var, len(fs))
	for j, f := range fs {
		vars[j] = d.variable(f)
	}
	return vars
}

func (d *decoder) structFields(fs []field) ([]*types.Var, []string) {
	d.unique(fs)
	vars := make([]*types.Var, len(fs))
	tags := make([]string, len(fs))
	for j, f := range fs {
		vars[j] = types.NewField(token.NoPos, d.pkg(f.Package), f.Name, d.resolve(f.Type), f.Embedded)
		tags[j] = f.Tag
	}
	return vars, tags
}

func (d *decoder) resolve(id int) types.Type {
	if id < 1 || id >= len(d.built) {
		reject("bad type reference %d", id)
	}
	if t := d.built[id]; t != nil {
		return t
	}
	if d.visiting[id] || d.depth >= maxDepth {
		reject("cyclic or deep type")
	}
	d.visiting[id] = true
	d.depth++
	t := d.build(id)
	d.visiting[id] = false
	d.depth--
	d.built[id] = t
	return t
}

func (d *decoder) build(id int) types.Type {
	n := &d.Nodes[id-1]
	var t types.Type
	switch n.Kind {
	case "basic":
		t = types.Typ[n.Basic]
	case "error":
		t = types.Universe.Lookup("error").Type()
	case "pointer":
		t = types.NewPointer(d.resolve(n.Elem))
	case "slice":
		t = types.NewSlice(d.resolve(n.Elem))
	case "array":
		t = types.NewArray(d.resolve(n.Elem), n.Length)
	case "chan":
		t = types.NewChan(types.ChanDir(n.Direction), d.resolve(n.Elem))
	case "map":
		t = types.NewMap(d.resolve(n.Key), d.resolve(n.Elem))
	case "struct":
		vars, tags := d.structFields(n.Fields)
		t = types.NewStruct(vars, tags)
	case "tuple":
		t = d.tuple(n.Fields)
	case "func":
		var r *types.Var
		if n.Receiver != nil {
			r = d.variable(*n.Receiver)
		}
		params := d.tuple(n.Fields)
		if n.Variadic {
			if params.Len() == 0 {
				reject("no variadic parameter")
			}
			if _, ok := params.At(params.Len() - 1).Type().(*types.Slice); !ok {
				reject("invalid variadic parameter")
			}
		}
		t = types.NewSignatureType(r, nil, nil, params, d.tuple(n.Results), n.Variadic)
	case "interface":
		methods := d.methods(id)
		embedded := make([]types.Type, len(n.Embedded))
		for i, typ := range n.Embedded {
			embedded[i] = d.resolve(typ)
		}
		iface := types.NewInterfaceType(methods, embedded)
		if n.Implicit {
			iface.MarkImplicit()
		}
		t = iface
	default:
		reject("unknown type kind %q", n.Kind)
	}
	return t
}
