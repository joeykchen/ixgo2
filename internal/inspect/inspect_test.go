package inspect_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/inspect"
	"github.com/joeykchen/ixgo2/internal/vm"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestFilterChecksWholeImage(t *testing.T) {
	p, err := compiler.Compile("calls.go", `package main
func Other() int { return 7 }
func Hidden(){ println(Other()) }
func Shown(){ Hidden() }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	r, err := inspect.Read(data, "Shown", nil)
	if err != nil || len(r.Functions) != 1 {
		t.Fatalf("filter: %v, %v", r, err)
	}
	for _, want := range []string{"source location", "invalid function", "invalid host call"} {
		t.Run(want, func(t *testing.T) {
			var img image.Program
			files, err := image.Decode(data, &img)
			if err != nil {
				t.Fatal(err)
			}
			for i := range img.Functions {
				f := &img.Functions[i]
				if f.Name != "Hidden" {
					continue
				}
				if want == "source location" {
					f.Locations = nil
					break
				}
				for pc, in := range f.Code {
					op, _ := engine.DescribeOpcode(in.Op)
					if want == "invalid function" && engine.HasFunctionID(op) || want == "invalid host call" && op == vm.Host {
						f.Code[pc].A = 0xffff
						break
					}
				}
			}
			bad, err := image.Encode(files, &img)
			if err != nil {
				t.Fatal(err)
			}
			_, err = ixgo2.BytecodeImports(bad)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("imports: %v", err)
			}
			if _, readErr := inspect.Read(bad, "Shown", nil); readErr == nil || readErr.Error() != err.Error() {
				t.Fatalf("read: %v, imports: %v", readErr, err)
			}
		})
	}
}
