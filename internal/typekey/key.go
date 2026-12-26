// Package typekey encodes Go declaration identities shared by type archives
// and the source compiler. The bytecode runtime compares completed keys.
package typekey

import (
	"fmt"
	"go/types"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/host"
)

func packagePath(p *types.Package) string {
	if p.Path() == "script" {
		return p.Name()
	}
	return p.Path()
}

// ConcreteName names a closed instantiation without its package qualifier.
// Type arguments use the same identity as method lookup, including aliases,
// nested declarations and packages with matching short names.
func ConcreteName(t *types.Named) string {
	var k Writer
	k.WriteString(t.Obj().Name())
	k.WriteByte('[')
	for i := range t.TypeArgs().Len() {
		if i > 0 {
			k.WriteByte(',')
		}
		k.Add(t.TypeArgs().At(i))
	}
	k.WriteByte(']')
	return k.String()
}

// Recurse through host parameter types. A spelling such as []Alias
// must compare equal to []int even across separate type checkers.
type Writer struct {
	host.SignatureWriter
	Qualify func(*Writer, *types.TypeName)
}

func (key *Writer) Add(typ types.Type) {
	switch t := types.Unalias(typ).(type) {
	case *types.Basic:
		key.WriteString(types.Typ[t.Kind()].Name())
	case *types.Named:
		obj := t.Obj()
		if pkg := obj.Pkg(); pkg != nil {
			if key.Qualify != nil {
				key.Qualify(key, obj)
			} else {
				key.WriteString(packagePath(pkg))
			}
			key.WriteByte('.')
		}
		// A concrete archive declaration has no TypeArgs. Its synthesized
		// name ends in ']', which cannot occur in a Go identifier. Restore
		// the final argument separator required by the v6 signature format.
		if prefix, ok := strings.CutSuffix(obj.Name(), "]"); ok && t.TypeArgs().Len() == 0 {
			key.WriteString(prefix)
			key.WriteString(",]")
			return
		}
		key.WriteString(obj.Name())
		if args := t.TypeArgs(); args.Len() > 0 {
			key.WriteByte('[')
			for arg := range args.Types() {
				key.Add(arg)
				key.WriteByte(',')
			}
			key.WriteByte(']')
		}
	case *types.Signature:
		in, out := t.Params(), t.Results()
		key.Function(t.Variadic(), in.Len(), out.Len(),
			func(i int) { key.Add(in.At(i).Type()) },
			func(i int) { key.Add(out.At(i).Type()) })
	case interface{ Elem() types.Type }:
		// Every container key ends with the recursively normalized element.
		switch u := t.(type) {
		case *types.Map:
			key.WriteString("map[")
			key.Add(u.Key())
			key.WriteByte(']')
		case *types.Pointer:
			key.WriteByte('*')
		case *types.Slice:
			key.WriteString("[]")
		case *types.Array:
			key.Array(u.Len())
		case *types.Chan:
			key.Channel(int(u.Dir()))
		}
		key.Add(t.Elem())
	case *types.Struct:
		key.WriteString("struct{")
		for i := range t.NumFields() {
			f := t.Field(i)
			fmt.Fprintf(key, "%q%t%q", f.Id(), f.Embedded(), t.Tag(i))
			key.Add(f.Type())
			key.WriteByte(';')
		}
		key.WriteByte('}')
	case *types.Interface:
		key.WriteString("interface{")
		for m := range t.Methods() {
			key.WriteString(strconv.Quote(m.Id()))
			key.Add(m.Type())
			key.WriteByte(';')
		}
		key.WriteByte('}')
	default:
		key.WriteString(types.TypeString(t, packagePath))
	}
}
