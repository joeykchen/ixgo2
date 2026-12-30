package image_test

import (
	"reflect"
	"slices"
	"testing"
	"time"
	"unicode"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestPublishWithoutNativeExports(t *testing.T) {
	calls := 0
	opt := compiler.Options{ScalarType: func(string, string, reflect.Type) reflect.Type {
		calls++
		return nil
	}}
	const src = "package main; type Count int; var N Count; func Run() Count { return N }"
	p, err := opt.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	h := x.Host{Entries: []string{"Run"}}
	first, err := x.Publish(p, h)
	if err != nil {
		t.Fatal(err)
	}
	again, err := x.Publish(first.Linked, h)
	if err != nil || !slices.Equal(first.Data, again.Data) || !reflect.DeepEqual(first.Manifest, again.Manifest) {
		t.Fatalf("republished image %s as %s: %v", first.Manifest.ImageID, again.Manifest.ImageID, err)
	}
}

func TestImageScalarBinding(t *testing.T) {
	const src = `package time
 type Weekday int
 type Day=Weekday
 type Month int
 var G Day=3
 func Pair()(Day,int,Month){return 1,2,3}
 func Box()any{return Weekday(4)}
 func Unbox(v any)Day{return v.(Day)}
 func Callback()func()Month{return func()Month{return 6}}
 `
	count := 0
	opt := compiler.Options{ScalarType: func(path, name string, under reflect.Type) reflect.Type {
		count++
		if path != "time" || under != reflect.TypeFor[int]() {
			t.Fatal(path, name, under)
		}
		if name == "Weekday" {
			return reflect.TypeFor[time.Weekday]()
		}
		return reflect.TypeFor[time.Month]()
	}}
	p, err := opt.CompileFiles(map[string]string{"time.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := x.ExplainEntryPoints(p, "Box")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rows, func(row x.EntryRetention) bool {
		return row.Name == "Pair" && row.Reason == "export.site" && row.Parent == -1
	}) {
		t.Fatal("missing host result root", rows)
	}
	wire := ixgotest.Marshal(t, p)
	for _, opt := range []compiler.Options{{}, {ScalarType: func(string, string, reflect.Type) reflect.Type { return nil }}, {ScalarType: func(string, string, reflect.Type) reflect.Type { return reflect.TypeFor[int]() }}, {ScalarType: func(string, string, reflect.Type) reflect.Type { panic("unavailable") }}} {
		if q, e := opt.LoadBytecode(wire, nil); q != nil || e == nil {
			t.Fatal("accepted unresolved host type")
		}
	}
	for range 2 {
		count = 0
		p, err = opt.LoadBytecode(wire, nil)
		if err != nil || count != 2 {
			t.Fatal(err, count)
		}
		clear(wire)
		i := ixgotest.New(t, p)
		g, ok := i.Global("G")
		if !ok || g.Interface() != time.Wednesday {
			t.Fatal(g)
		}
		if got := ixgotest.Invoke(t, i, "Pair").Interface(); !reflect.DeepEqual(got, []any{time.Monday, 2, time.March}) {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "Box").Interface(); got != time.Thursday {
			t.Fatal(got)
		}
		if got := ixgotest.Invoke(t, i, "Unbox", x.Any(time.Friday)).Interface(); got != time.Friday {
			t.Fatal(got)
		}
		callback := ixgotest.Invoke(t, i, "Callback").Func()
		if got := ixgotest.Call(t, callback).Interface(); got != time.June {
			t.Fatal(got)
		}
		if got := ixgotest.GoFunc(t, callback).(func() time.Month)(); got != time.June {
			t.Fatal(got)
		}
		wire = ixgotest.Marshal(t, p)
	}
}

func TestImageStructLayout(t *testing.T) {
	const src = "package unicode;type Range16 struct{Lo,Hi,Stride uint16};func Get()any{return Range16{1,2,3}}"
	typ := reflect.TypeFor[unicode.Range16]()
	opt := compiler.Options{StructType: func(string, string, reflect.Type) reflect.Type { return typ }}
	p, e := opt.CompileFiles(map[string]string{"record.go": src}, nil)
	if e != nil {
		t.Fatal(e)
	}
	wire := ixgotest.Marshal(t, p)
	for _, bad := range []reflect.Type{nil, reflect.TypeFor[unicode.Range32](), reflect.TypeFor[uint16]()} {
		opt.StructType = func(string, string, reflect.Type) reflect.Type { return bad }
		if q, e := opt.LoadBytecode(wire, nil); q != nil || e == nil {
			t.Fatal("accepted", bad)
		}
	}
}
