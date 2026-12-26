// Package typekey encodes Go declaration identities shared by type archives
// and the source compiler. The bytecode runtime compares completed keys.
package typekey

import (
	"fmt"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/host"
)

// ScriptPath is the root package's private import path. Public identity
// uses its package name so independent type checkers can address it.
const ScriptPath = "script"

func Path(p *types.Package) string {
	if p.Path() == ScriptPath {
		return p.Name()
	}
	return p.Path()
}

// ConcreteName names an archived instance without its package qualifier.
// Type arguments use the method key, so aliases and nested declarations
// survive a round trip even if the type parameter is absent from the layout.
func ConcreteName(t *types.Named) string {
	var k Writer
	k.name(t, false)
	return k.String()
}

// A named type stops recursion at its declaration, including for Node[T]
// containing *Node[T]. Only the v6 key needs a final argument separator.
func (k *Writer) name(t *types.Named, wire bool) {
	name, args := t.Obj().Name(), t.TypeArgs()
	switch {
	case args.Len() != 0:
		k.WriteString(name)
		k.WriteByte('[')
		for i := range args.Len() {
			if i != 0 {
				k.WriteByte(',')
			}
			k.Add(args.At(i))
		}
	case archivedInstance(name):
		// Decoded declarations already carry the full argument list.
		k.WriteString(name[:len(name)-1])
	default:
		k.WriteString(name)
		return
	}
	if wire {
		k.WriteByte(',')
	}
	k.WriteByte(']')
}

func archivedInstance(name string) bool {
	base, args, ok := strings.Cut(name, "[")
	return ok && base != "_" && token.IsIdentifier(base) && len(args) > 1 && strings.HasSuffix(args, "]")
}

// Of returns a v6 signature key with the standard package qualifier.
func Of(t types.Type) string {
	var k Writer
	k.Add(t)
	return k.String()
}

// Writer identifies a type across separate type checkers. The REPL
// supplies its own qualifier to distinguish local declarations.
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
				key.WriteString(Path(pkg))
			}
			key.WriteByte('.')
		}
		key.name(t, true)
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
		key.WriteString(types.TypeString(t, Path))
	}
}
