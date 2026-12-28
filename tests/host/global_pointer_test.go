package host_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestGlobalScalarPointer(t *testing.T) {
	var ptrs []any
	bindings := x.Bindings{"watch": x.HostFunc[func(any)](func(f x.CallFrame) { ptrs = append(ptrs, f.ScalarPointer(0)) })}
	const src = `package main
 var Enabled = true
 var Name = "old"
 var Size = 1.5
 var Width float32 = 2.5
 var Offset int16 = 12
 var Index uint = 1
 var Keys = map[*float64]int{&Size: 1}
 var Count = 2
 func Watch(){ watch(&Enabled); watch(&Name); watch(&Size); watch(&Count); watch(&Width); watch(&Offset); watch(&Index) }
 func Update() bool {
     if Keys[&Size]!=1 || Enabled || Name != "host" || Size != 7 || Count != 10 || Width != 4.5 || Offset != -2 || Index != 6 {return false}
     Enabled=true; Name="done"; Size++; Count++; Width*=2; Offset--; Index++
     return true
 }`
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"main.go": src}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		for _, globalFirst := range []bool{false, true} {
			i := ixgotest.New(t, prog)
			ptrs = nil
			if !globalFirst {
				ixgotest.Invoke(t, i, "Watch")
			}
			var globals []any
			for _, name := range []string{"Enabled", "Name", "Size", "Count", "Width", "Offset", "Index"} {
				ptr, ok := i.GlobalAddr(name)
				if !ok {
					t.Fatal(name)
				}
				globals = append(globals, ptr)
			}
			if globalFirst {
				ixgotest.Invoke(t, i, "Watch")
			}
			if !slices.Equal(globals, ptrs) {
				t.Fatalf("global first=%t: globals %v, watched %v", globalFirst, globals, ptrs)
			}
			flag, name, size, count := ptrs[0].(*bool), ptrs[1].(*string), ptrs[2].(*float64), ptrs[3].(*int)
			width, offset, index := ptrs[4].(*float32), ptrs[5].(*int16), ptrs[6].(*uint)
			*width, *offset, *index = 4.5, -2, 6
			*flag, *name, *size, *count = false, "host", 7, 10
			if !ixgotest.Invoke(t, i, "Update").Bool() || !*flag || *name != "done" || *size != 8 || *count != 11 ||
				*width != 9 || *offset != -3 || *index != 7 {
				t.Fatal("lost a write")
			}
		}
	}
}
