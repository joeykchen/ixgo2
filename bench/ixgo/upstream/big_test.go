package upstream

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/qiniu/x/xgo/ng"
)

const ngPath = "github.com/qiniu/x/xgo/ng"

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Name: "big", Path: "math/big",
		NamedTypes: map[string]reflect.Type{"Rat": reflect.TypeFor[big.Rat]()},
		Funcs:      map[string]reflect.Value{"NewRat": reflect.ValueOf(big.NewRat)}})
	ixgo.RegisterPackage(&ixgo.Package{Name: "ng", Path: ngPath,
		NamedTypes: map[string]reflect.Type{"Bigrat": reflect.TypeFor[ng.Bigrat]()},
		Funcs:      map[string]reflect.Value{"Bigrat_Init__2": reflect.ValueOf(ng.Bigrat_Init__2)}})
}

// Source packages preserve the pointer identity and promoted methods used
// by the generated Go. The private host does all arithmetic. Its opaque
// value lives in a slice so Rat, like big.Rat, is not comparable.
func bindBigRat(hosts ixgo2.Bindings) {
	hosts["math/big"] = ixgo2.SourcePackage{"rat.go": `package big
import "bridge"
type Rat struct { value []any }
func NewRat(a, b int64) *Rat { return &Rat{[]any{bridge.New([]int64{a, b})}} }
func (r *Rat) String() string { return bridge.Text(r.value).(string) }
func (r *Rat) Add(a, b *Rat) *Rat {
    r.value = []any{bridge.Add([]any{a.value, b.value})}
    return r
}
`}
	hosts[ngPath] = ixgo2.SourcePackage{"bigrat.go": `package ng
import "math/big"
type Bigrat struct { *big.Rat }
func Bigrat_Init__2(r *big.Rat) Bigrat { return Bigrat{r} }
func (a Bigrat) XGo_Add(b Bigrat) Bigrat { return Bigrat{new(big.Rat).Add(a.Rat, b.Rat)} }
`}
	native := func(v any) ng.Bigrat {
		if x := v.([]any); len(x) > 0 {
			return ng.Bigrat_Init__2(x[0].(*big.Rat))
		}
		return ng.Bigrat_Init__2(new(big.Rat))
	}
	hosts["bridge.New"] = func(v any) any {
		x := v.([]int64)
		return big.NewRat(x[0], x[1])
	}
	hosts["bridge.Text"] = func(v any) any { return native(v).String() }
	hosts["bridge.Add"] = func(v any) any {
		x := v.([]any)
		return native(x[0]).XGo_Add(native(x[1])).Rat
	}
}

func TestReplayBigRat(t *testing.T) {
	checkMainOutput(t, gshTests, "TestBig", "1/1\n")
}

func TestBigRatArithmetic(t *testing.T) {
	const src = `package main
import ("fmt";"math/big";"github.com/qiniu/x/xgo/ng")
func main() {
    p := big.NewRat(9223372036854775807, 3)
    a := ng.Bigrat_Init__2(p)
    if a.Rat != p { panic("constructor lost pointer") }
    b := ng.Bigrat_Init__2(big.NewRat(17, -7))
    sum := a.XGo_Add(b)
    if sum.Rat == p || sum.Rat == b.Rat { panic("addition returned operand") }
    fmt.Println(a, b, sum)
    fmt.Println((ng.Bigrat).XGo_Add(sum, a))
    var z big.Rat
    fmt.Println(z.String(), z.Add(p, b.Rat).String())
}`
	var out bytes.Buffer
	hosts := ixgo2.PrintBindings(&out)
	bindBigRat(hosts)
	p, err := compiler.Compile("main.go", src, hosts)
	if err != nil {
		t.Fatal(err)
	}
	a, b := ng.Bigrat_Init__2(big.NewRat(math.MaxInt64, 3)), ng.Bigrat_Init__2(big.NewRat(17, -7))
	sum := a.XGo_Add(b)
	want := fmt.Sprintln(a, b, sum) + fmt.Sprintln(sum.XGo_Add(a)) + fmt.Sprintln(new(big.Rat).String(), sum.String())
	if ref := (probe{name: "main"}).reference(src, &replayFixture{}); ref.Failure != "" || ref.Print != want {
		t.Fatalf("ixgo: %+v, want %q", ref, want)
	}
	for _, budget := range []int{limit, 1} {
		out.Reset()
		if err := runHosted(t, p, budget, false); err != nil || out.String() != want {
			t.Fatalf("budget %d: %v, got %q want %q", budget, err, out.String(), want)
		}
	}
}
