package upstream

import (
	"go/constant"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/go/constant"
	_ "github.com/goplus/ixgo/testdata/direct_call/github.com/goplus/ixgo/testdata/direct_call/pkg"
	generated "github.com/goplus/ixgo/testdata/direct_call/pkg"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayGeneratedDirectCalls(t *testing.T) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT to the ixgo source tree")
	}
	dir := filepath.Join(root, "testdata/direct_call")
	if _, err := ixgo.Run(filepath.Join(dir, "cmd"), nil, 0); err != nil {
		t.Fatal("ixgo.Run:", err)
	}
	read := func(file string) string {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	src := read("cmd/main.go")
	lib := ixgo2.SourcePackage{"pkg.go": read("pkg/pkg.go")}
	for _, direct := range []bool{false, true} {
		var calls [4]int
		hosts := ixgo2.Bindings{generatedPkg: lib}
		if direct {
			bindGenerated(hosts, &calls)
		}
		p, err := compiler.Compile("main.go", src, hosts)
		if err != nil {
			t.Fatal("compile", direct, err)
		}
		for _, budget := range []int{limit, 1} {
			calls = [4]int{}
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			f, err := i.Bind("main")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = invoke(f, budget); err != nil {
				t.Fatal("run", direct, budget, err)
			}
			if direct && calls != [4]int{1, 1, 1, 1} {
				t.Fatal("adapters", calls)
			}
		}
	}
}

const generatedPkg = "github.com/goplus/ixgo/testdata/direct_call/pkg"

func bindGenerated(hosts ixgo2.Bindings, calls *[4]int) {
	hosts[generatedPkg+".Add"] = ixgo2.DirectFunc(func(c ixgo2.FunctionCall) ixgo2.Value {
		calls[0]++
		return ixgo2.Int(generated.Add(c.Arg(0).Int(), c.Arg(1).Int()))
	})
	hosts[generatedPkg+".Inspect"] = ixgo2.DirectFunc(func(c ixgo2.FunctionCall) ixgo2.Value {
		calls[1]++
		typ := c.Arg(0).Interface().(reflect.Type)
		v := c.Arg(1).Interface().(constant.Value)
		return ixgo2.Int(generated.Inspect(typ, v))
	})
	hosts[generatedPkg+".Number.Value"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		calls[2]++
		return ixgo2.Int(generated.Number(c.Receiver().Int()).Value())
	})
	hosts[generatedPkg+".(*Number).Value"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		calls[3]++
		n := generated.Number(c.Receiver().Int())
		return ixgo2.Int((*generated.Number).Value(&n))
	})
}
