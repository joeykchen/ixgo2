package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectNewArray(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Pair [2]int
    func(p *Pair) Add(n int){p[0]+=n}
    func(p Pair) Double()Pair{return Pair{p[0]*2,p[1]*2}}
    func run()bool{
        typ:=reflect.TypeOf((*Pair)(nil)).Elem()
        v:=reflect.New(typ).Elem()
        a:=v.Index(0)
        if !v.CanSet()||!a.CanAddr()||v.Type()!=typ{return false}
        a.SetInt(2)
        v.Addr().MethodByName("Add").Call([]reflect.Value{reflect.ValueOf(5)})
        got:=v.MethodByName("Double").Call(nil)[0]
        if got.Index(0).Int()!=14||!got.IsValid(){return false}
        v.Set(reflect.ValueOf(Pair{4,6}))
        return a.Int()==4&&v.Interface().(Pair)[1]==6
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("reflected array")
	}
}

func TestReflectAddressIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Child struct{N int; secret string}
    type Parent struct{Child}
    func run()bool{
        x:=Parent{}
        v:=reflect.ValueOf(&x).Elem().Field(0)
        n:=v.Field(0)
        if !n.CanSet()||v.Field(1).CanSet()||n.Addr().Interface().(*int)!=&x.N{return false}
        n.SetInt(9)
        if x.N!=9{return false}
        v.Set(reflect.ValueOf(Child{N:4}))
        y:=reflect.New(reflect.TypeOf(0))
        y.Elem().Set(n)
        *y.Interface().(*int)++
        return n.Int()==4&&y.Elem().Int()==5
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("lost reflected address")
	}
}

func TestReflectNilAndInvalidSet(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type N int
    func run()(ok bool){
        if reflect.ValueOf((*N)(nil)).Elem().IsValid(){return false}
        a:=N(4)
        v:=reflect.ValueOf(&a).Elem()
        defer func(){ok=recover()!=nil&&a==4}()
        v.Set(reflect.ValueOf(6))
        return false
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("incorrect reflection assignment")
	}
}

func TestReflectRecordArray(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 type Item struct{N int}
 type Items [2]Item
 func run()bool{
  ref:=reflect.New(reflect.TypeOf(Items{})).Elem()
  n:=ref.Index(1).Field(0)
  n.SetInt(7)
  first:=ref.Interface().(Items)
  ref.Set(reflect.ValueOf(Items{{N:2},{N:9}}))
  return ref.Len()==2 && n.Int()==9 && first[1].N==7 && ref.Index(0).Interface().(Item).N==2
 }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("lost field identity")
	}
}

func TestReflectNestedSlices(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Chain []Chain
	type Item struct {Count int}
	func sum(rows ...[]int)int{
		total:=0
		for _,r:=range rows { for _,x:=range r { total+=x } }
		return total
	}
	func run()bool{
		var empty Chain
		if !reflect.ValueOf(empty).IsNil(){return false}
		items:=[]Item{{1}}
		reflect.ValueOf(items).Index(0).Field(0).SetInt(42)
		grid:=[][]int{nil,{1,2}}
		v:=reflect.ValueOf(grid)
		if v.IsNil() || v.Len()!=2 || !v.Index(0).IsNil() || !v.Index(0).CanSet(){return false}
		v.Index(0).Set(reflect.ValueOf([]int{3,4}))
		v.Index(1).Index(0).SetInt(5)
		p:=v.Index(0).Addr().Interface().(*[]int)
		*p=append(*p,10)
		if len(grid[0])!=3 || grid[1][0]!=5{return false}
		tree:=Chain{nil}
		tree[0]=tree
		t:=reflect.ValueOf(tree).Index(0)
		if t.Len()!=1 || t.Index(0).Type()!=t.Type(){return false}
		fn:=reflect.ValueOf(sum)
		a:=fn.Call([]reflect.Value{v.Index(0),v.Index(1)})[0].Int()
		b:=fn.CallSlice([]reflect.Value{v})[0].Int()
		return a==24 && b==a && items[0].Count==42
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectInterfaceAssignment(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func take(n int) {}
	func rejects(f func()) (ok bool) {
		defer func() { ok = recover() != nil }()
		f()
		return
	}
	func run() bool {
		var empty any
		dst := []any{1}
		cell := reflect.ValueOf(dst).Index(0)
		cell.Set(reflect.ValueOf(&empty).Elem())
		if dst[0] != nil { return false }
		dst[0] = 42
		num := []int{0}
		out := reflect.ValueOf(num).Index(0)
		if !rejects(func(){ out.Set(cell) }) { return false }
		if !rejects(func(){ reflect.ValueOf(take).Call([]reflect.Value{cell}) }) { return false }
		out.Set(cell.Elem())
		return num[0] == 42
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectInterfaceMethodSets(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Small interface { Value() int }
	type Large interface { Small; Extra() }
	type N int
	func (n N) Value() int { return int(n) }
	func (n N) Extra() {}
	func narrow(x Small) bool { return x == nil }
	func widen(x Large) {}
	func run() (ok bool) {
		var large Large
		source := reflect.ValueOf(&large).Elem()
		if !reflect.ValueOf(narrow).Call([]reflect.Value{source})[0].Bool() { return false }
		appended := reflect.Append(reflect.ValueOf([]any{}), source)
		if !appended.Index(0).IsNil() { return false }
		large = N(7)
		var small Small
		dest := reflect.ValueOf(&small).Elem()
		dest.Set(source)
		if small.Value() != 7 { return false }
		defer func(){ ok = recover() != nil }()
		reflect.ValueOf(widen).Call([]reflect.Value{dest})
		return false
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

type reflectedError int

func (reflectedError) Error() string { return "test" }
func (reflectedError) Extra()        {}

func TestReflectHostInterfaces(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func transfer(src, dst, items any) {
		var e error
		v := reflect.ValueOf(&e).Elem()
		v.Set(reflect.ValueOf(src).Elem())
		reflect.ValueOf(dst).Elem().Set(v)
		reflect.Append(reflect.ValueOf(items), v)
	}
	func wrong(dst any) {
		var e interface{ Error() int }
		reflect.ValueOf(dst).Elem().Set(reflect.ValueOf(&e).Elem())
	}`, nil)
	var empty error
	var typed error = (*reflectedError)(nil)
	var extended interface {
		error
		Extra()
	} = reflectedError(7)
	var erased any = extended
	var wrong interface{ Error() int }
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		move := ixgotest.Bind(t, i, "transfer")
		var dst error
		backing := make([]error, 1)
		for _, tc := range []struct {
			src  any
			want error
		}{
			{&extended, extended}, {&empty, nil}, {&typed, typed},
		} {
			if _, err := move.Call(x.Any(tc.src), x.Any(&dst), x.Any(backing[:0])); err != nil {
				t.Fatal(err)
			}
			if dst != tc.want || backing[0] != tc.want {
				t.Fatalf("source %T: Set=%#v Append=%#v want=%#v", tc.src, dst, backing[0], tc.want)
			}
		}
		for _, src := range []any{&erased, &wrong} {
			if _, err := move.Call(x.Any(src), x.Any(&dst), x.Any(backing[:0])); err == nil {
				t.Errorf("accepted %T as error", src)
			}
		}
		if _, err := ixgotest.Bind(t, i, "wrong").Call(x.Any(&dst)); err == nil {
			t.Fatal("accepted script Error() int as host error")
		}
	}
}
