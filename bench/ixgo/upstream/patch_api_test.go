package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	_ "github.com/goplus/ixgo/pkg/database/sql"
	"github.com/joeykchen/ixgo2/compat/abi"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/stdlib/sql"
)

// Exercise a one-instruction budget in addition to the corpus replay.
func TestReplaySQLNull(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "test/patch/database/sql/main.go", "TestPatch").Source
	checkPatchProgram(t, src, sql.Bindings)
}

func TestReplayABI(t *testing.T) {
	checkPatchProgram(t, `package main
 import "github.com/goplus/ixgo/x/abi"
 func main(){
  x:=abi.TypeFor[int]()
  if x==nil||x!=abi.TypeFor[int]()||x==abi.TypeFor[string]()||x.Kind()!=abi.Int||x.Kind().String()!="int"||x.Size()!=8||x.Align()!=8 {panic("identity")}
  data:=[]byte{7}
  abi.Escape(data)[0]=9
  if data[0]!=9 {panic("alias")}
 }`, abi.Bindings)
}

func checkPatchProgram(t *testing.T, src string, bind func() x.Bindings) {
	t.Helper()
	if code, err := ixgo.NewContext(0).RunFile("main.go", src, nil); err != nil || code != 0 {
		t.Fatalf("ixgo exit=%d: %v", code, err)
	}
	p, err := compiler.Compile("main.go", src, bind())
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, bind())
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		for _, budget := range []int{limit, 1} {
			if err := runHosted(t, program, budget, false); err != nil {
				t.Fatalf("budget %d: %v", budget, err)
			}
		}
	}
}
