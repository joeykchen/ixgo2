//go:build contracts

package contracts

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/github.com/goplus/ixgo/x/abi"
	"github.com/joeykchen/ixgo2/compat/abi"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Exercise the original host entry before trying any script wrapper.
func TestEntryMigration(t *testing.T) {
	const imports = `import "github.com/goplus/ixgo/x/abi"; `
	for _, tc := range []struct{ name, src, refType, category string }{
		{"plain", `func Frame()int{return 42}`, "int", "direct"},
		{"named", `type ID int;func Frame() ID{return 42}`, "main.ID", "adapt"},
		{"pointer", `func Frame()*int{n:=42;return &n};func Read()int{return *Frame()}`, "*int", "script-only"},
		{"record", `type Point struct{X int};func Frame()Point{return Point{42}};func Read()int{return Frame().X}`, "main.Point", "script-only"},
		{"map", `var m=map[string]int{"x":1};func Frame()map[string]int{return m};func Read()int{return m["x"]}`, "map[string]int", "adapt"},
		{"known", imports + `func Frame()bool{return abi.TypeFor[int]()==abi.TypeFor[int]()}`, "bool", "direct"},
		{"dynamic", imports + `func Frame()bool{return abi.TypeOf(42)==abi.TypeFor[int]()}`, "bool", "compile-rejected"},
	} {
		t.Run(tc.category+"/"+tc.name, func(t *testing.T) {
			src := "package main\n" + tc.src
			want := entryReference(t, src, tc.refType)
			b := abi.Bindings()
			p, err := compiler.Compile("main.go", src, b)
			if tc.category == "compile-rejected" {
				if err == nil || !strings.Contains(err.Error(), "abi.TypeOf") {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
				i := ixgotest.New(t, program)
				f, err := i.Bind("Frame")
				if tc.category == "script-only" {
					if err == nil || !strings.Contains(err.Error(), "result 1:") || !strings.Contains(err.Error(), "script-only") {
						t.Fatal(err)
					}
					if v := ixgotest.Invoke(t, i, "Read").Int(); v != 42 {
						t.Fatal(v)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				v := ixgotest.Call(t, f)
				switch tc.name {
				case "map":
					v.Interface().(map[string]int)["x"] = 42
					if n := ixgotest.Invoke(t, i, "Read").Int(); n != 1 {
						t.Fatal(n)
					}
					x.MapFromValue[string, int](v)["x"] = 44
					if n := ixgotest.Invoke(t, i, "Read").Int(); n != 44 {
						t.Fatal(n)
					}
					if n := ixgotest.Run(t, program, "Read").Int(); n != 1 {
						t.Fatal(n)
					}
				default:
					if v.Interface() != want {
						t.Fatal(v, want)
					}
				}
			}
		})
	}
}

func TestEntryScalarAdapter(t *testing.T) {
	opt := compiler.Options{ScalarType: func(path, name string, base reflect.Type) reflect.Type {
		if path == "time" && name == "Weekday" && base == reflect.TypeFor[int]() {
			return reflect.TypeFor[time.Weekday]()
		}
		return nil
	}}
	p, err := opt.CompileFiles(map[string]string{"main.go": "package time;type Weekday int;func Frame()Weekday{return 3}"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	q, err := opt.LoadBytecode(ixgotest.Marshal(t, p), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		if got := ixgotest.Run(t, program, "Frame").Interface(); got != time.Wednesday {
			t.Fatal(got)
		}
	}
}

func entryReference(t *testing.T, src, refType string) any {
	t.Helper()
	ref, err := ixgo.NewContext(ixgo.SupportMultipleInterp).LoadInterp("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	want, err := ref.RunFunc("Frame")
	if err != nil || fmt.Sprintf("%T", want) != refType {
		t.Fatalf("ixgo: %T %v %v", want, want, err)
	}
	switch v := want.(type) {
	case *int:
		if *v != 42 {
			t.Fatal(*v)
		}
	case map[string]int:
		v["x"] = 42
		if n, err := ref.RunFunc("Read"); err != nil || n != 42 {
			t.Fatal(n, err)
		}
	}

	if refType == "main.ID" {
		return int(reflect.ValueOf(want).Int())
	}
	return want
}
