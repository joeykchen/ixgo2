package language_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestSequenceBuiltins(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      any
	}{
		{"full", `func run()([]int,[]int,int){
            a:=[]int{1,2,3,4}; b:=a[1:2:3]; b=append(b,8);return a,b,cap(b)
        }`, []any{[]int{1, 2, 8, 4}, []int{2, 8}, 2}},
		{"overlap", `func run()([]string,int){
            a:=[]string{"a","b","c","d"};n:=copy(a[1:],a[:3]);clear(a[1:2])
            return append(a[:2],a[1:3]...),n
        }`, []any{[]string{"a", "", "", "b"}, 3}},
		{"text", `type T string
        func run()(string,int){a:=make([]byte,2);n:=copy(a,T("good"));a=append(a,T("你好")...);return string(a)[1:],n}`, []any{"o你好", 2}},
		{"multi", `func pair()([]string,string){return []string{"a"},"b"}
        func run()[]string {a:=append(pair());return append(a,"c","d")}`, []string{"a", "b", "c", "d"}},
		{"nil", `func run()bool{var xs []float64;return xs[:]==nil && append(xs,nil...)==nil && append(xs)==nil}`, true},
		{"deferred", `func run()(v []rune){v=[]rune("abc");defer clear(v[1:]);return}`, []rune{'a', 0, 0}},
		{"clearMap", `func run()int{ m:=map[string]int{"a":1};clear(m);return len(m) }`, 0},
		{"bounds", `func run()(ok bool){ defer func(){ok=recover()!=nil}();a:=[]int{1};_=a[:2];return false }`, true},
		{"order", `var trace int
        func idx(v int)int {trace=10*trace+v;return v}
        func run()(string,int){s:="abcd";return s[idx(1):idx(3)],trace}`, []any{"bc", 13}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prog := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{1, 1000} {
				f := ixgotest.Func(t, prog, "run")
				f.PropagateHostPanics = true
				f.Budget = budget
				v, err := f.Call()
				for n := 0; n < 200 && errors.Is(err, x.ErrBudget); n++ {
					v, err = f.Resume()
				}
				if err != nil || !reflect.DeepEqual(v.Interface(), tc.want) {
					t.Fatalf("%d: got %#v %v, want %#v", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}
