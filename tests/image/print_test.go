package image_test

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImagePrint(t *testing.T) {
	const src = `import "fmt"
 type T struct{X int; Label string; Next *int}
 type Show struct{ Format int }
 func (Show) String() string{return "method"}
 func run() string {
    var a any = "str"; var z any; var n *int; var t *T
    v := T{7, "hi", nil}
    var boxed any = &v
    println(v, Show{})
    println(a, z)
    return fmt.Sprintf("%T %T %T %v %v %v %v",a,z,boxed,v,&v,t,n) + " " + fmt.Sprint(1, Show{}, 2)
 }`
	const want = "string <nil> *main.T {7 hi <nil>} &{7 hi <nil>} <nil> <nil> 1 method 2"
	output := regexp.MustCompile(`^\{7 hi <nil>\} method\n\(0x[0-9a-f]+,0x[0-9a-f]+\) \(0x0,0x0\)\n$`)
	var original bytes.Buffer
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, x.PrintAnyBindings(&original)))
	for _, budget := range []int{x.DefaultBudget, 1} {
		var out bytes.Buffer
		p, err := (x.LoadOptions{}).LoadBytecode(data, x.PrintAnyBindings(&out))
		if err != nil {
			t.Fatal(err)
		}
		run := ixgotest.Func(t, p, "run")
		run.Budget = budget
		got, err := run.Call()
		for step := 0; step < 500 && err == x.ErrBudget; step++ {
			got, err = run.Resume()
		}
		if err != nil || got.Text() != want || !output.Match(out.Bytes()) || original.Len() != 0 {
			t.Fatal(budget, err, got, out.String(), original.String())
		}
		data = ixgotest.Marshal(t, p)
	}
}
