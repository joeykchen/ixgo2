package compiler

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const projectionSource = `package main
type Shape struct{ raw any }
func (s *Shape) Project() any {
	if s == nil { return -5 }
	if s.raw == nil { s.raw = 3 }
	return s.raw
}
type Derived struct{ Shape }
func adapt(v any) any {
	if p,ok:=v.(interface{ Project() any });ok{return p.Project()}
	return v
}
func via(v any) any {return consume(adapt(v))}
func direct(v any) any {return consume(v)}
func miss(n int) int {v:=any(4);for i:=0;i<n;i++{v=via(v)};return v.(int)}
func base(n int) int {v:=any(4);for i:=0;i<n;i++{v=direct(v)};return v.(int)}
func match(n int)int{ x:=new(Derived);x.raw=7; var out any;for i:=0;i<n;i++ {out=via(x)};return out.(int)}
`

func TestInterfaceProjection(t *testing.T) {
	const src = projectionSource + `
func pair(a,b any) int {return join(adapt(a),adapt(b))}
func reverse(a,b any) int {return pair(b,a)}
func (s *Shape) set(v any){ s.raw=adapt(v) }
func changed(v any) any {
	if p,ok:=v.(interface{ Project() any });ok{return p.Project()}
	return "absent"
}
func run()int{
	var nilShape *Shape
	x:=new(Derived)
	first:=via(x).(int)
	if first!=3 || x.raw!=first || via(nil)!=nil || via(nilShape)!=-5 || changed(42)!="absent" { return -1 }
	var s Shape
	s.set(x)
	if s.raw!=3 || via([]int{1,2}).([]int)[1]!=2 { return -2 }
	x.raw = 4
	return reverse(x,1)+pair(2,x)+pair(1,2)+adapt(4).(int)
}
func fault(){ via(-1) }
func two(x any)int{return join(adapt(x),adapt(x))}
func repeat()int{return two(7)}
`
	var trace leafTrace
	p, q := hostPrograms(t, "projection.go", src, engine.Bindings{
		"consume": engine.HostFunc[func(any) any](func(f engine.CallFrame) {
			trace.events = append(trace.events, "consume")
			v := f.Any(0)
			if v == -1 {
				panic("host fault")
			}
			f.SetAny(0, v)
		}),
		"join": func(a, b any) int {
			trace.events = append(trace.events, "join")
			return 10*a.(int) + b.(int)
		},
	})
	for _, prog := range []*engine.Program{p, q} {
		plans := prog.ExplainPlan()
		for name, want := range map[string]string{
			"adapt": "leaf", "via": "host-leaf", "pair": "host-leaf", "reverse": "host-leaf",
			"two": "host-leaf", "changed": "", "set": "",
		} {
			if plan := namedPlan(t, plans, name); plan.FastPath != want {
				t.Errorf("%s: got %q, want %q", name, plan.FastPath, want)
			}
		}
		miss := bindProgram(t, prog)("miss")
		inst := engine.State(miss).Instance
		var calls, failures int
		inst.SetFuncHookFor([]string{"adapt"}, func(engine.DebugInfo) { calls++ }, nil)
		if v, err := miss.Call(engine.Int(3)); err != nil || v.Int() != 4 || calls != 3 {
			t.Fatal(v, err, calls)
		}
		inst.SetFuncHook(nil, nil)
		inst.SetPanic(func(info *engine.PanicInfo) {
			if !info.CommaOK || info.Function != "adapt" {
				t.Fatal(info)
			}
			failures++
		})
		if v, err := miss.Call(engine.Int(3)); err != nil || v.Int() != 4 || failures != 6 {
			t.Fatal(v, err, failures)
		}
	}
	for _, fn := range engine.CodeOf(q).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	for _, name := range []string{"run", "fault", "repeat"} {
		fast, slow := bindProgram(t, p)(name), bindProgram(t, q)(name)
		for n := 1; n <= 64; n++ {
			got, want := trace.run(fast, n), trace.run(slow, n)
			if !reflect.DeepEqual(got, want) || name == "run" && got.result != 54 || name == "fault" && got.fault == "" || name == "repeat" && got.result != 77 {
				t.Fatalf("%s budget %d: %+v and %+v", name, n, got, want)
			}
		}
	}
}

func TestPointerBoxLoop(t *testing.T) {
	const src = projectionSource + `
type pair struct{ a,b int }
func retained()bool {
	p,q:=&pair{1,2},&pair{3,4}
	want:=[]*int{&p.a,&p.a,&p.b,&q.b,nil,&p.b}
	out:=make([]any,len(want))
	for j,v:=range want{ out[j]=consume(v) }
	p.a=42
	for j,v:=range out { if v.(*int)!=want[j] {return false} }
	return *out[0].(*int)==42 && *out[3].(*int)==4
}
`
	p, q := hostPrograms(t, "pointer.go", src, engine.Bindings{
		"consume": engine.HostFunc[func(any) any](func(f engine.CallFrame) { f.SetAny(0, f.Any(0)) }),
	})
	for _, prog := range []*engine.Program{p, q} {
		bind := bindProgram(t, prog)
		f := bind("match")
		checkPlanAllocations(t, "repeated pointer argument", func(n int) {
			if v, err := f.Call(engine.Int(n)); err != nil || v.Int() != 7 {
				t.Fatal(v, err)
			}
		})
		for _, budget := range []int{1, engine.DefaultBudget} {
			if v, err := invokeGoParity(bind("retained"), budget); err != nil || !v.Bool() {
				t.Fatal(v, err)
			}
		}
	}
}

func BenchmarkProjection(b *testing.B) {
	p, err := Compile("projection.go", projectionSource, engine.Bindings{
		"consume": engine.HostFunc[func(any) any](func(f engine.CallFrame) { f.SetAny(0, f.Any(0)) }),
	})
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"miss", "base", "match"} {
		b.Run(name, func(b *testing.B) {
			fn := bindProgram(b, p)(name)
			want := 4
			if name == "match" {
				want = 7
			}
			b.ReportAllocs()
			for b.Loop() {
				v, err := fn.Call(engine.Int(1000))
				if err != nil || v.Int() != want {
					b.Fatal(v, err)
				}
			}
		})
	}
}
