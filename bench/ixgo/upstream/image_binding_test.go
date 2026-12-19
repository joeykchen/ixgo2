//go:build instruction

package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/reflectx"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedScalarBindings(t *testing.T) {
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	const file = "binding.go"
	src := symbolSource(t, "bytecode_test.go", "TestNumericBindingWithoutCompilerState")
	wire, _ := exportSource(t, file, src, mode)
	opt := compiler.Options{ScalarType: reflectx.NamedTypeOf}
	p, err := opt.CompileFiles(map[string]string{file: src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		p = reloadProgram(t, p, opt)
		pair := loadedPair(t, wire, mode, p, budget)
		pair.checkLoadedInt("Entry", 116)
		v := pair.call("Run", x.Int(8))
		if v.Int() != 82 || reflect.TypeOf(v.Interface()).Name() != "number" {
			t.Fatal(v.Interface(), v.Type())
		}
	}
}
