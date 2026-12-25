package engine

import (
	"fmt"
	"go/token"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/reflectx"
)

type imageReflection struct {
	Elem, Key int
	Methods   []imageReflectedMethod
	Signature *imageSignature
}

type imageSignature struct {
	In, Out                   []int
	Variadic, Invoke, Factory int
}

func (s *ReflectSignature) image() *imageSignature {
	ids := make([]int, len(s.In)+len(s.Out))
	save := func(tuple []*DynamicType) []int {
		if len(tuple) == 0 {
			return nil
		}
		dst := takeWindow(&ids, len(tuple))
		for i, t := range tuple {
			dst[i] = t.ID
		}
		return dst
	}
	v := &imageSignature{In: save(s.In), Out: save(s.Out), Invoke: s.invoke.imageID(), Factory: s.factory.imageID()}
	if s.Variadic != nil {
		v.Variadic = s.Variadic.ID
	}
	return v
}

type imageReflectedMethod struct {
	Name, Path, Identity                             string
	Abstract, Signature, Expression, Wrapper, Target int
}

func (v *symbolWriter) saveAdapters(t *DynamicType) (*imageReflection, error) {
	var a imageReflection
	if t.Signature != nil {
		a.Signature = t.Signature.image()
	}
	if t.Elem != nil {
		a.Elem = t.Elem.ID
	}
	if t.MapKey != nil {
		a.Key = t.MapKey.ID
	}
	for _, m := range t.Listed {
		if m.Abstract == nil && m.Signature == nil {
			continue
		}
		item := imageReflectedMethod{Name: m.Name, Path: m.Path}
		if m.Abstract != nil {
			item.Abstract = v.saveView(m.Abstract) + 1
			if item.Abstract == 0 {
				return nil, fmt.Errorf("ixgo2: unsupported abstract method %s", m.Name)
			}
		} else {
			if m.Expr == nil || m.Wrapper == nil || m.Target == nil {
				return nil, fmt.Errorf("ixgo2: incomplete method %s", m.Name)
			}
			item.Signature, item.Expression = m.Signature.ID, m.Expr.ID
			item.Target, item.Wrapper = m.Target.imageID(), m.Wrapper.imageID()
			if v.p.code.Symbols != nil {
				item.Identity = v.p.code.Symbols.Methods[m.Wrapper]
			}
		}
		a.Methods = append(a.Methods, item)
	}
	if a.Signature == nil && a.Elem == 0 && a.Key == 0 && len(a.Methods) == 0 {
		return nil, nil
	}
	return &a, nil
}

// Callback identities and captures are available only after linking all
// function bodies. No reflected code runs while the module is loading.
func (v *imageSymbols) linkAdapters(p *Program, bound map[int]*DynamicType, views []Type) error {
	for _, item := range v.Views {
		a := item.Adapter
		if a == nil {
			continue
		}
		t := bound[item.ID]
		if !t.hasView() {
			return fmt.Errorf("ixgo2: missing reflected type %d", item.ID)
		}
		if a.Elem != 0 {
			if item.Element == 0 || v.Views[item.Element-1].ID != a.Elem || !bound[a.Elem].hasView() ||
				!(item.Kind == reflect.Pointer && t.Kind == PointerKind || item.Kind == reflect.Array && t.Kind.IsArray() ||
					item.Kind == reflect.Slice && t.Kind.IsSlice() || item.Kind == reflect.Map && t.Kind.IsMap() ||
					item.Kind == reflect.Chan && t.Kind.IsChannel()) {
				return fmt.Errorf("ixgo2: invalid element descriptor for %s", t.Name)
			}
			t.Elem = bound[a.Elem]
		}
		if a.Key != 0 {
			key := bound[a.Key]
			if !t.Kind.IsMap() || t.Elem == nil || !key.hasView() || !key.View.Comparable() ||
				(key.Kind != t.Kind.key() && !(key.Kind.IsArray() && t.Kind.key() == ArrayKind)) {
				return fmt.Errorf("ixgo2: invalid map key for %s", t.Name)
			}
			t.MapKey = key
		}
		if sig := a.Signature; sig != nil {
			if t.Kind != Callable || !functionView(t.View) || !sig.link(p, bound, t) {
				return fmt.Errorf("ixgo2: invalid reflection signature for %s", t.Name)
			}
		}
		for _, m := range a.Methods {
			x, ok := m.resolve(p, t, bound, views)
			if !ok {
				return fmt.Errorf("ixgo2: invalid reflected method %s.%s", t.Name, m.Name)
			}
			t.Listed = append(t.Listed, x)
		}
	}
	return nil
}

func (m imageReflectedMethod) resolve(p *Program, t *DynamicType, bound map[int]*DynamicType, views []Type) (ReflectedMethod, bool) {
	x := ReflectedMethod{Name: m.Name, Path: m.Path}
	if m.Abstract != 0 {
		if !t.Kind.IsInterface() || m.Abstract < 1 || m.Abstract > len(views) || m.Wrapper != 0 || m.Target != 0 || m.Signature != 0 || m.Expression != 0 {
			return x, false
		}
		x.Abstract = views[m.Abstract-1]
		return x, functionView(x.Abstract)
	}
	x.Wrapper, x.Target = p.imageFunction(m.Wrapper), p.imageFunction(m.Target)
	x.Signature, x.Expr = bound[m.Signature], bound[m.Expression]
	if !token.IsExported(m.Name) || !matchesMethod(x.Wrapper, x.Signature) || !matchesMethod(x.Target, x.Expr) {
		return x, false
	}
	if x.Wrapper.Name != m.Name || !x.Wrapper.MethodWrap || len(x.Wrapper.Captures) != 1 {
		return x, false
	}
	if p.code.Symbols != nil {
		p.code.Symbols.Methods[x.Wrapper] = m.Identity
	}
	return x, true
}

func functionView(t Type) bool {
	v, ok := t.(*reflectx.ScriptType)
	return ok && v.ReflectKind == reflect.Func
}

func matchesMethod(f *Function, t *DynamicType) bool {
	return f != nil && t.hasView() && t.Kind == Callable && functionView(t.View) && f.SignatureID == t.ID
}

// All type views and function bodies are present by this point. Each
// adapter belongs to exactly one signature and carries no operation data.
func (v *imageSignature) link(p *Program, bound map[int]*DynamicType, t *DynamicType) bool {
	n, m := len(v.In), len(v.Out)
	types := make([]*DynamicType, n+m)
	s := &ReflectSignature{In: types[:n:n], Out: types[n:]}
	resolve := func(dst []*DynamicType, ids []int) bool {
		for i, id := range ids {
			dst[i] = bound[id]
			if !dst[i].hasView() {
				return false
			}
		}
		return true
	}
	if !resolve(s.In, v.In) || !resolve(s.Out, v.Out) {
		return false
	}
	if v.Variadic != 0 {
		s.Variadic = bound[v.Variadic]
		if n == 0 || !s.In[n-1].variadicSliceOf(s.Variadic) {
			return false
		}
	}
	if v.Invoke != 0 {
		f := p.imageFunction(v.Invoke)
		call := Instruction{Op: OpIndirect, D: Reg(2 + n), A: 1, B: 2}
		if !f.validReflectCall(call, 0) || f.Name != "<reflect.Call>" || f.Size != 2+n+m ||
			len(f.Captures) != 0 || f.Variadic ||
			!slices.Equal(f.Params, []Kind{ReflectValueKind, ReferenceSlice}) || !slices.Equal(f.Results, []Kind{ReferenceSlice}) {
			return false
		}
		s.BindInvoker(f)
	}
	if v.Factory != 0 {
		f := p.imageFunction(v.Factory)
		matches := func(t *DynamicType, k Kind) bool { return t.Kind == k }
		call := Instruction{Op: OpIndirect, D: Reg(n + 2), A: Reg(n + 1), B: Reg(n + 2)}
		if !f.validReflectCall(call, Reg(n+3)) || f.Name != "reflect.makeFunc" || f.Size != n+3+m ||
			!f.MethodWrap || f.SignatureID == 0 ||
			len(f.Captures) != 1 || int(f.Captures[0].Dst) != n || f.Variadic != (s.Variadic != nil) ||
			!slices.EqualFunc(s.In, f.Params, matches) || !slices.EqualFunc(s.Out, f.Results, matches) {
			return false
		}
		s.BindFactory(f)
	}
	t.Signature = s
	return true
}

// The total frame size alone cannot distinguish input and output windows.
func (f *Function) validReflectCall(call Instruction, result Reg) bool {
	return f != nil && len(f.Operations) == 0 && len(f.Code) >= 4 &&
		f.Code[0].Op == OpBuiltin && f.Code[0].A == 0 && f.Code[1] == call &&
		f.Code[2].Op == OpBuiltin && f.Code[2].A == 1 &&
		f.Code[3] == (Instruction{Op: OpReturn, D: result})
}
