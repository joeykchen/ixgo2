package language_test

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNumericSequences(t *testing.T) {
	const script = `
    func collect(xs ...T) []T { return xs }
    func run(v any) ([3]T, []T, T) {
        var zero []T
        var nils any=zero
        if nils==nil || nils.([]T)!=nil || collect()!=nil || make([]T,0)==nil {panic("nil")}
        s:=make([]T,1,6)
        s[0]=v.(T)
        s=append(s,2)
        s=append(s,3,4)
        if len(s)!=4 || cap(s)!=6 {panic("header")}
        a:=[3]T(s)
        before:=a
        p:=(*[3]T)(s)
        p[1]++
        if a!=before || p[1]!=3 {panic("snapshot")}
        view:=a[:]
        a=[3]T{1,2,3}
        if view[0]!=1 || a!=[3]T{1,2,3} {panic("overwrite")}
        clear(view[1:])
        if copy(view[1:],s[1:3])!=2 {panic("copy")}
        out:=append(collect(a[0],a[1])[:2:2],s[2:]...)
        var sum T
        for _,n:=range out {sum+=n}
        return before,out,sum
    }`
	for _, v := range []x.Value{
		x.Int8(-124), x.Int16(-12345), x.Int64(math.MinInt64), x.Uint(^uint(0)),
		x.Uint16(math.MaxUint16), x.Uint32(math.MaxUint32), x.Uint64(math.MaxUint64),
		x.Uintptr(^uintptr(0)), x.Float32(1.125), x.Float(2.25), x.Rune(-1101),
	} {
		t.Run(v.Type(), func(t *testing.T) {
			inst := ixgotest.New(t, ixgotest.Compile(t, strings.ReplaceAll(script, "T", v.Type()), nil))
			f := ixgotest.Bind(t, inst, "run")
			for _, n := range []int{1, 1000} {
				f.Budget = n
				result, err := f.Call(x.Any(v.Interface()))
				for errors.Is(err, x.ErrBudget) {
					result, err = f.Resume()
				}
				if err != nil {
					t.Fatal(err)
				}
				got := result.Results()
				elem := reflect.TypeOf(v.Interface())
				a := reflect.ValueOf(got[0].Interface())
				if a.Type() != reflect.ArrayOf(3, elem) || a.Index(0).Interface() != v.Interface() {
					t.Fatalf("array %#v", a.Interface())
				}
				s := reflect.ValueOf(got[1].Interface())
				if s.Type() != reflect.SliceOf(elem) || s.Len() != 4 || got[1].Type() != "[]"+v.Type() {
					t.Fatalf("slice %#v", s.Interface())
				}
				for i, n := range []int{1, 3, 3, 4} {
					if s.Index(i).Interface() != reflect.ValueOf(n).Convert(elem).Interface() {
						t.Fatalf("slice %#v", s.Interface())
					}
				}
				if got[2].Interface() != reflect.ValueOf(11).Convert(elem).Interface() {
					t.Fatal("sum", got[2].Interface())
				}
			}
			collect := ixgotest.Bind(t, inst, "collect")
			if got := reflect.ValueOf(ixgotest.Call(t, collect).Interface()); !got.IsNil() || got.Type() != reflect.SliceOf(reflect.TypeOf(v.Interface())) {
				t.Fatal("nil tail", got)
			}
			if got := reflect.ValueOf(ixgotest.Call(t, collect, v, v).Interface()); got.Len() != 2 || got.Index(1).Interface() != v.Interface() {
				t.Fatal("tail", got)
			}
			if _, err := collect.Call(x.Bool(false)); err == nil {
				t.Fatal("accepted wrong argument")
			}
		})
	}
}

func TestNarrowSequences(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
    type N int16
    func run() bool {
        s:=[]N{32767}
        s[0]++
        if s[0]!=-32768 {return false}
        f:=[]float32{16777216}
        f[0]++
        return f[0]==16777216
    }
    func bounds(n int)(ok bool) {
        defer func(){ok=recover()!=nil}()
        a:=[]uint32{1,2}
        a[n]=3
        return
    }
    `, nil))
	if !ixgotest.Invoke(t, inst, "run").Bool() {
		t.Fatal("width lost on update")
	}
	for _, n := range []int{-1, 0, 1, 2} {
		if ixgotest.Invoke(t, inst, "bounds", x.Int(n)).Bool() != (n < 0 || n > 1) {
			t.Fatal("index", n)
		}
	}
}
