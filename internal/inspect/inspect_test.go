package inspect_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/inspect"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	"github.com/joeykchen/ixgo2/internal/vm"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestImageFormatAgreement(t *testing.T) {
	p := ixgotest.Compile(t, "func Run() int { return 42 }", nil)
	host := ixgo2.PublicationHost{Entries: []string{"Run"}}
	for _, tc := range []struct {
		plan           *ixgo2.ClassPlan
		version, other byte
	}{
		{nil, 7, 8},
		{&ixgo2.ClassPlan{Root: bytecode.Class{Name: "Project"}}, 8, 7},
	} {
		p.SetClasses(tc.plan)
		data := ixgotest.Marshal(t, p)
		q, manifest, err := host.Inspect(data)
		if err != nil || manifest.Format != int(tc.version) || !bytes.Equal(ixgotest.Marshal(t, q), data) {
			t.Fatalf("version %d: manifest format %d, round trip error %v", tc.version, manifest.Format, err)
		}
		report, err := inspect.Read(data, "", nil)
		if err != nil || !strings.HasPrefix(report.Summary, string(data[:4])+" ") {
			t.Fatalf("version %d: report %+v, error %v", tc.version, report, err)
		}
		// Swapping two valid headers leaves the body and its checksum intact.
		data[3] = '0' + tc.other
		_, readErr := inspect.Read(data, "", nil)
		_, scanErr := ixgo2.BytecodeImports(data)
		_, _, linkErr := host.Inspect(data)
		for _, err := range []error{readErr, scanErr, linkErr} {
			if err == nil || !strings.Contains(err.Error(), "incompatible bytecode header") {
				t.Errorf("version %d under header %d: read %v, scan %v, link %v", tc.version, tc.other, readErr, scanErr, linkErr)
				break
			}
		}
	}
}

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
					op := in.Op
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
