//go:build contracts

// Package contracts isolates ixgo's process-wide registrations from the
// upstream corpus. Every source has a typed result observed with native Go.
package contracts

import (
	_ "embed"
	"fmt"
	"go/ast"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/bufio"
	_ "github.com/goplus/ixgo/pkg/bytes"
	_ "github.com/goplus/ixgo/pkg/cmp"
	_ "github.com/goplus/ixgo/pkg/container/heap"
	_ "github.com/goplus/ixgo/pkg/container/list"
	_ "github.com/goplus/ixgo/pkg/context"
	_ "github.com/goplus/ixgo/pkg/encoding/base64"
	_ "github.com/goplus/ixgo/pkg/encoding/binary"
	_ "github.com/goplus/ixgo/pkg/encoding/csv"
	_ "github.com/goplus/ixgo/pkg/encoding/hex"
	_ "github.com/goplus/ixgo/pkg/encoding/json"
	_ "github.com/goplus/ixgo/pkg/encoding/xml"
	_ "github.com/goplus/ixgo/pkg/errors"
	_ "github.com/goplus/ixgo/pkg/fmt"
	_ "github.com/goplus/ixgo/pkg/hash/crc32"
	_ "github.com/goplus/ixgo/pkg/io"
	_ "github.com/goplus/ixgo/pkg/io/fs"
	_ "github.com/goplus/ixgo/pkg/iter"
	_ "github.com/goplus/ixgo/pkg/maps"
	_ "github.com/goplus/ixgo/pkg/math"
	_ "github.com/goplus/ixgo/pkg/math/big"
	_ "github.com/goplus/ixgo/pkg/math/bits"
	_ "github.com/goplus/ixgo/pkg/math/cmplx"
	_ "github.com/goplus/ixgo/pkg/net/url"
	_ "github.com/goplus/ixgo/pkg/path"
	_ "github.com/goplus/ixgo/pkg/path/filepath"
	_ "github.com/goplus/ixgo/pkg/reflect"
	_ "github.com/goplus/ixgo/pkg/regexp"
	_ "github.com/goplus/ixgo/pkg/slices"
	_ "github.com/goplus/ixgo/pkg/sort"
	_ "github.com/goplus/ixgo/pkg/strconv"
	_ "github.com/goplus/ixgo/pkg/strings"
	_ "github.com/goplus/ixgo/pkg/sync"
	_ "github.com/goplus/ixgo/pkg/sync/atomic"
	_ "github.com/goplus/ixgo/pkg/text/template"
	_ "github.com/goplus/ixgo/pkg/time"
	_ "github.com/goplus/ixgo/pkg/unicode"
	_ "github.com/goplus/ixgo/pkg/unicode/utf8"
	"github.com/joeykchen/ixgo2/bench/ixgo/contracts/host"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/common"
	"github.com/joeykchen/ixgo2/stdlib/extended"
	"github.com/joeykchen/ixgo2/stdlib/jsonv1"
)

//go:embed cases.tsv
var cases string

func hosts() x.Bindings {
	const path = "github.com/joeykchen/ixgo2/bench/ixgo/contracts/host"
	named := map[string]reflect.Type{"Plain": reflect.TypeFor[host.Plain](), "ID": reflect.TypeFor[host.ID](), "Point": reflect.TypeFor[host.Point](), "Counter": reflect.TypeFor[host.Counter]()}
	functions := map[string]any{
		"Overlap":        host.Overlap,
		"Overlap64":      host.Overlap64,
		"Chain":          host.Chain,
		"Empty":          host.Empty,
		"Boxed":          host.Boxed,
		"Callback":       host.Callback,
		"Recut":          host.Recut,
		"Pair":           host.Pair,
		"New":            host.New,
		"Bump":           host.Bump,
		"Take":           host.Take,
		"Size":           host.Size,
		"CallPoint":      host.CallPoint,
		"CallMap":        host.CallMap,
		"CallPtr":        host.CallPtr,
		"CallMut":        host.CallMut,
		"CallNested":     host.CallNested,
		"CallFunc":       host.CallFunc,
		"Alias":          host.Alias,
		"ByID":           host.ByID,
		"UseMap":         host.UseMap,
		"Echo":           host.Echo,
		"Check":          host.Check,
		"CheckID":        host.CheckID,
		"CheckIDs":       host.CheckIDs,
		"UseMethod":      host.UseMethod,
		"CheckPlain":     host.CheckPlain,
		"EchoAny":        host.EchoAny,
		"SetBoth":        host.SetBoth,
		"SetSame":        host.SetSame,
		"SetAnyTyped":    host.SetAnyTyped,
		"CheckArray":     host.CheckArray,
		"CheckSlice":     host.CheckSlice,
		"CheckIDsMap":    host.CheckIDsMap,
		"SetSameReflect": host.SetSameReflect,
		"CheckPtrs":      host.CheckPtrs,
		"CheckPtrs64":    host.CheckPtrs64,
		"CheckIDAny":     host.CheckIDAny,
		"CheckID64":      host.CheckID64,
	}
	p := &ixgo.Package{Path: path, Name: "host", NamedTypes: named, Funcs: map[string]reflect.Value{}, Vars: map[string]reflect.Value{"G": reflect.ValueOf(&host.G)}}
	b := x.Bindings{path + ".G": &host.G}
	for k, t := range named {
		b[path+"."+k] = t
	}
	for k, f := range functions {
		p.Funcs[k] = reflect.ValueOf(f)
		b[path+"."+k] = f
	}
	ixgo.RegisterPackage(p)
	return b
}

func TestContracts(t *testing.T) {
	b := common.Bindings()
	maps.Copy(b, extended.Bindings())
	maps.Copy(b, jsonv1.Bindings())
	api := hosts()
	for line := range strings.Lines(cases) {
		row := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 4)
		if len(row) != 4 {
			t.Fatalf("invalid fixture %q", line)
		}
		group, name, want, src := row[0], row[1], row[2], "package main\n"+row[3]
		t.Run(group+"/"+name, func(t *testing.T) {
			check := func(engine string, v any, err error) {
				if err != nil {
					t.Fatalf("%s execution: %v", engine, err)
				}
				if got := fmt.Sprintf("%T:%v", v, v); got != want {
					t.Errorf("%s returned %q, want %q", engine, got, want)
				}
			}
			host.G = 0
			got, err := reference(src)
			check("ixgo", got, err)
			bindings := b
			if group == "host" {
				bindings = api
			}
			p, err := compiler.Compile("main.go", src, bindings)
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			data, err := x.MarshalBytecode(p)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			q, err := (x.LoadOptions{}).LoadBytecode(data, bindings)
			if err != nil {
				t.Fatalf("link: %v", err)
			}
			for j, program := range []*x.Program{p, q} {
				host.G = 0
				i, e := program.New()
				if e != nil {
					t.Fatalf("init: %v", e)
				}
				fn, e := i.Bind("Frame")
				if e != nil {
					t.Fatalf("bind: %v", e)
				}
				v, e := fn.Call()
				check([2]string{"ixgo2", "reloaded"}[j], v.Interface(), e)
			}
		})
	}
}

func reference(src string) (any, error) {
	c := ixgo.NewContext(ixgo.EnableCachedReg | ixgo.SupportMultipleInterp)
	f, e := c.ParseFile("main.go", src)
	if e != nil {
		return nil, e
	}
	p, e := c.LoadAstPackage("main", &ast.Package{Name: "main", Files: map[string]*ast.File{"main.go": f}})
	if e != nil {
		return nil, e
	}
	i, e := c.NewInterp(p)
	if e != nil {
		return nil, e
	}
	defer i.UnsafeRelease()
	if e = i.RunInit(); e != nil {
		return nil, e
	}
	return i.RunFunc("Frame")
}
