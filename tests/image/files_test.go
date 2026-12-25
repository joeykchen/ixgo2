package image_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestEntryPointSourceFiles(t *testing.T) {
	p, err := compiler.CompileFiles(map[string]string{
		"a.go":      "package main;func Run() bool{return inspect()}",
		"unused.go": "package main;func unused(){}",
		"z.go": `package main
import "runtime"
//line task.xgo:50:1
func inspect() bool {
	_,file,line,ok:=runtime.Caller(0)
	return ok && file=="task.xgo" && line==51
}`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	full := ixgotest.Marshal(t, p)
	data, err := x.MarshalEntryPoints(p, "Run")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("unused.go")) || !bytes.Contains(full, []byte("unused.go")) || !bytes.Equal(full, ixgotest.Marshal(t, p)) {
		t.Fatal("pruning did not isolate the entry point files")
	}
	pruned, err := x.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p), pruned} {
		if !ixgotest.Run(t, q, "Run").Bool() {
			t.Fatal("lost caller position")
		}
	}
}

func BenchmarkImageFiles(b *testing.B) {
	files := make(map[string]string)
	for j := range 256 {
		files[fmt.Sprintf("f%03d.go", j)] = fmt.Sprintf("package main\nfunc F%d(i int) int {return i+%d}\n", j, j)
	}
	p, err := compiler.CompileFiles(files, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, entries := range []bool{false, true} {
		name := "All"
		if entries {
			name = "Entry"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var data []byte
			for b.Loop() {
				if entries {
					data, err = x.MarshalEntryPoints(p, "F255")
				} else {
					data, err = x.MarshalBytecode(p)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(data)), "bytes/image")
		})
	}
}
