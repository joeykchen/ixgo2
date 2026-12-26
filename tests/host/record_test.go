//go:build !ixgo2_noreflect

package host_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostRecordSignatures(t *testing.T) {
	var live *HostRecord
	checkHostResult(t, `import "example/host"
	func run()int{
		p:=host.New(38)
		p.N++
		if !host.Seen(39)||host.Inc(p)!=p||p.N!=40{return -1}
		if *p!=(host.Record{N:40}) || *p==(host.Record{}) {return -2}
		n:=host.Visit(func(v host.Record)int{return v.N+1},*p)
		return int(host.Add(host.ID(n)))
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.ID":     reflect.TypeFor[HostID](),
		"example/host.New":    func(n int) *HostRecord { live = &HostRecord{n}; return live },
		"example/host.Seen":   func(n int) bool { return live.N == n },
		"example/host.Inc": func(p *HostRecord) *HostRecord {
			if p != live {
				t.Fatal("lost host identity")
			}
			p.N++
			return p
		},
		"example/host.Visit": func(fn func(HostRecord) int, v HostRecord) int { return fn(v) },
		"example/host.Add":   func(n HostID) HostID { return n + 1 },
	}, 42)
}

func TestWeakHostRecord(t *testing.T) {
	checkHostResult(t, `import ("example/host";"weak")
 func run()int{
  p:=host.New()
  w,f:=weak.Make(p),weak.Make(&p.N)
  if w.Value()!=p || f.Value()!=&p.N || weak.Make(p)!=w{return -1}
  *f.Value()+=2
  return w.Value().N
 }`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.New":    func() *HostRecord { return &HostRecord{40} },
	}, 42)
}

type HostReader interface{ Read() int }

func (*HostRecord) HiddenFromScripts() int { return -1 }

func TestRegisteredInterfaceMethods(t *testing.T) {
	const src = `import "example/host"
	func run()int{
		r:=&host.Record{N:21}
		return r.Read()+host.Use(r)
	}`
	h := x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Reader": reflect.TypeFor[HostReader](),
		"example/host.Use":    func(r HostReader) int { return r.Read() },
	}
	checkHostResult(t, src, h, 42)
	if _, err := compiler.Compile("test.go", `package main;import "example/host";func run(){new(host.Record).HiddenFromScripts()}`, h); err == nil {
		t.Fatal("exposed an unrelated method")
	}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	delete(h, "example/host.Reader")
	if _, err := (x.LoadOptions{}).LoadBytecode(data, h); err == nil {
		t.Fatal("reloaded without contract")
	}
	if _, err := compiler.Compile("test.go", "package main;"+src, h); err == nil {
		t.Fatal("exposed a method without a contract")
	}
}

func TestReloadContractMethods(t *testing.T) {
	type both interface {
		HostReader
		HiddenFromScripts() int
	}
	const src = `import "example/host"
	func run() int {
		p:=&host.Record{N:43}
		return p.Read()+p.HiddenFromScripts()
	}`
	h := x.Bindings{
		"example/host.Record":   reflect.TypeFor[HostRecord](),
		"example/host.Contract": reflect.TypeFor[both](),
	}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	load := (x.LoadOptions{}).LoadBytecode
	t.Run("both", func(t *testing.T) {
		t.Parallel()
		p, err := load(data, h)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
			t.Fatal(got)
		}
	})
	t.Run("partial", func(t *testing.T) {
		t.Parallel()
		partial := h.Clone()
		partial["example/host.Contract"] = reflect.TypeFor[HostReader]()
		if _, err := load(data, partial); err == nil || !strings.Contains(err.Error(), "missing contract") {
			t.Fatalf("expected missing contract, got %v", err)
		}
	})
}

func TestHostRecordIdentity(t *testing.T) {
	var a, b HostRecord
	checkHostResult(t, `import "example/host"
	func run()int{
		p,q:=host.Get(),host.Get()
		if p!=q || p==host.Other() || any(p)!=any(q) {return -1}
		if &p.N!=&q.N || &p.N!=host.Field() {return -2}
		m:=map[any]int{p:40,&p.N:2}
		*p=host.Record{N:m[q]}
		before:=*q
		q.N+=m[host.Field()]
		if host.Other().N!=0 || before.N!=40 {return -3}
		byPtr:=map[*host.Record]int{p:42}
		if byPtr[q]!=42 {return -4}
		return host.Get().N
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Get":    func() *HostRecord { return &a },
		"example/host.Other":  func() *HostRecord { return &b },
		"example/host.Field":  func() *int { return &a.N },
	}, 42)
}

func TestHostRecordFieldBorrow(t *testing.T) {
	var live HostRecord
	checkHostResult(t, `import "example/host"
	func run()int{
		p:=host.Get()
		p.N=40
		if !host.Change(host.Get(),&p.N,func(n *int) {
			if n!=&p.N || p.N!=41 {panic("detached field")}
			p.N++
		}) {return -1}
		return p.N
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Get":    func() *HostRecord { return &live },
		"example/host.Change": func(v *HostRecord, n *int, fn func(*int)) bool {
			if v != &live || n != &v.N {
				return false
			}
			*n++
			fn(n)
			return v.N == 42
		},
	}, 42)
}

func TestWeakHostFieldAcrossReturns(t *testing.T) {
	var live HostRecord
	checkHostResult(t, `import ("example/host"; "weak"; "runtime")
	func run()int{
		f:=weak.Make(&host.Get().N)
		runtime.GC()
		if f.Value()!=host.Field() || weak.Make(host.Field())!=f {return -2}
		*f.Value()=42
		return host.Get().N
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Get":    func() *HostRecord { return &live },
		"example/host.Field":  func() *int { return &live.N },
	}, 42)
}

func TestHostRecordFieldReflection(t *testing.T) {
	var live HostRecord
	checkHostResult(t, `import ("example/host"; "reflect")
	func run() int {
		p := host.Get()
		field := reflect.ValueOf(p).Elem().Field(0)
		ptr := reflect.ValueOf(&p.N)
		q := field.Addr().Interface().(*int)
		if q != &p.N || q != host.Field() || ptr.Elem().Addr().Interface().(*int) != q { return -1 }
		if !field.Addr().Equal(ptr) || field.Addr().Interface() != any(&p.N) { return -2 }
		field.SetInt(40)
		*q += 2
		if field.Int() != 42 || ptr.Elem().Int() != 42 { return -3 }
		return host.Get().N
	}`, x.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Get":    func() *HostRecord { return &live },
		"example/host.Field":  func() *int { return &live.N },
	}, 42)
}

// Block-scoped names simulate two versions of the same host package.
func TestImageNamedResult(t *testing.T) {
	type ID int
	b := x.Bindings{"read": func() ID { return 1 }}
	p := ixgotest.Compile(t, "func run() int { return int(read()) + 40 }", b)
	b["read"] = func() ID { return 2 }
	if got := ixgotest.Run(t, ixgotest.Rebind(t, p, b), "run").Int(); got != 42 {
		t.Fatalf("compatible replacement returned %d", got)
	}
	{
		type ID string
		b["read"] = func() ID { return "abc" }
		if _, err := (x.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b); err == nil {
			t.Fatal("accepted a change in the underlying type of ID")
		}
	}
}

func TestImageRecordLayout(t *testing.T) {
	type Row struct{ A, B int }
	b := x.Bindings{"read": func() *Row { return &Row{1, 2} }}
	p := ixgotest.Compile(t, "func run() int { return read().A }", b)
	{
		type Row struct{ B, A int }
		b["read"] = func() *Row { return &Row{1, 2} }
		if _, err := (x.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b); err == nil {
			t.Fatal("accepted changed field order")
		}
	}
}
