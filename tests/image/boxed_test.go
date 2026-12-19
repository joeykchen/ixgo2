package image_test

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageBoxedOutput(t *testing.T) {
	const src = `import "fmt"
	func init(){ print("start:"); println(true,1) }
	func pair()(string,int){return "%02d",3}
	func run() (int, error){ fmt.Println(fmt.Sprint("a",2),fmt.Sprintf("%d",4)); return fmt.Printf(pair()) }`
	var original bytes.Buffer
	for _, h := range []x.Bindings{nil, x.PrintBindings(&original)} {
		p := ixgotest.Compile(t, src, h)
		data := ixgotest.Marshal(t, p)
		if _, e := x.LoadBytecode(data); (e == nil) != (h == nil) {
			t.Fatal(e)
		}
		for range 2 {
			var out bytes.Buffer
			q, e := (x.LoadOptions{}).LoadBytecode(data, x.PrintBindings(&out))
			if e != nil {
				t.Fatal(e)
			}
			got := ixgotest.Run(t, q, "run").Interface()
			if original.Len() != 0 || out.String() != "start:true 1\na2 4\n03" || !reflect.DeepEqual(got, []any{2, nil}) {
				t.Fatal(original.String(), out.String(), got)
			}
			data = ixgotest.Marshal(t, q)
		}
	}
}

func TestImageBoxedSpread(t *testing.T) {
	const src = `func run(v []any) string{return render("a",v...)}
	func send(v []any) {sink(v...)}`
	proc := x.Procedure{Signature: reflect.TypeFor[func(...any)](), MaxArgs: 1, Invoke: func(...any) { panic("original") }}
	h := x.Bindings{"sink": proc, "render": fmt.Sprintf}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	var opt compiler.Options
	for _, bad := range []any{nil, (func(string, ...any) string)(nil), fmt.Sprint} {
		h["render"] = bad
		if q, e := opt.LoadBytecode(data, h); q != nil || e == nil {
			t.Fatal("accepted", bad)
		}
	}
	h["render"] = func(prefix string, v ...any) string {
		if v == nil {
			return "nil"
		}
		if len(v) == 0 {
			return "empty"
		}
		v[0] = true
		return fmt.Sprint(prefix, cap(v))
	}
	for _, max := range []int{0, 2, -1} {
		proc.MaxArgs = max
		h["sink"] = proc
		if q, e := opt.LoadBytecode(data, h); q != nil || e == nil {
			t.Fatal("accepted", max)
		}
	}
	calls := 0
	proc.MaxArgs = 1
	proc.Invoke = func(...any) { calls++ }
	h["sink"] = proc
	q, e := opt.LoadBytecode(data, h)
	if e != nil {
		t.Fatal(e)
	}
	i := ixgotest.New(t, q)
	render, send := ixgotest.Bind(t, i, "run"), ixgotest.Bind(t, i, "send")
	v := make([]any, 1, 4)
	if ixgotest.Call(t, render, x.Anys(nil)).Text() != "nil" || ixgotest.Call(t, render, x.Anys([]any{})).Text() != "empty" || ixgotest.Call(t, render, x.Anys(v)).Text() != "a4" || v[0] != true {
		t.Fatal("lost spread slice")
	}
	ixgotest.Call(t, send, x.Anys(v))
	if _, e := send.Call(x.Anys(v[:2])); e == nil || !strings.Contains(e.Error(), "at most 1") || calls != 1 {
		t.Fatal(e, calls)
	}
}
