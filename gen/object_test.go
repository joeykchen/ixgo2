package gen_test

import (
	"encoding/json"
	"image"
	"io"
	"os"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/gen"
)

func ExampleHostSpec() {
	var group gen.Package
	if err := gen.Handle[*image.RGBA](&group, gen.Object{Methods: []string{"Opaque"}}); err != nil {
		panic(err)
	}
	if err := gen.Value[image.Rectangle](&group, gen.Object{Methods: []string{"Dx"}}); err != nil {
		panic(err)
	}
	spec := gen.HostSpec{Package: "geometry", Bindings: []gen.Package{group}}
	if err := json.NewEncoder(os.Stdout).Encode(spec); err != nil {
		panic(err)
	}
	// Output:
	// {"package":"geometry","bindings":[{"path":"image","objects":{"RGBA":{"methods":["Opaque"]},"Rectangle":{"methods":["Dx"],"value":true}}}]}
}

type private struct{}
type Generic[T any] struct{ Value T }
type Pointer *image.RGBA

func TestObjectRules(t *testing.T) {
	var p gen.Package
	obj := gen.Object{Methods: []string{"Read"}}
	if err := gen.Handle[io.Reader](&p, obj); err != nil {
		t.Fatal(err)
	}
	want := gen.Package{Path: "io", Objects: map[string]gen.Object{"Reader": obj}}
	for _, register := range []func(*gen.Package, gen.Object) error{
		gen.Handle[io.Reader], gen.Handle[*image.RGBA], gen.Value[image.Rectangle],
		gen.Handle[io.PipeReader], gen.Handle[**io.PipeReader], gen.Value[*io.PipeReader],
	} {
		if err := register(&p, gen.Object{}); err == nil || !reflect.DeepEqual(p, want) {
			t.Fatalf("invalid registration changed group: %+v (%v)", p, err)
		}
	}
}

func TestInvalidReceiver(t *testing.T) {
	for _, register := range []func(*gen.Package, gen.Object) error{
		gen.Handle[any], gen.Handle[error], gen.Handle[Pointer], gen.Handle[*private], gen.Value[struct{}], gen.Value[Generic[int]],
	} {
		var p gen.Package
		if err := register(&p, gen.Object{}); err == nil || p.Path != "" || p.Objects != nil {
			t.Fatalf("invalid rule: %+v (%v)", p, err)
		}
	}
	if gen.Handle[*image.RGBA](nil, gen.Object{}) == nil {
		t.Fatal("accepted missing binding group")
	}
	var group gen.Package
	if gen.Handle[*image.RGBA](&group, gen.Object{Value: true}) == nil ||
		gen.Handle[*image.RGBA](&group, gen.Object{Payload: "Data"}) == nil ||
		gen.Value[image.Rectangle](&group, gen.Object{Storage: &gen.Storage{}}) == nil || group.Path != "" {
		t.Fatal("accepted conflicting handle and value rules")
	}
}
