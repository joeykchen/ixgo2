package engine

import (
	"math"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

type hostRatio float64
type hostLabel string
type hostFlag bool
type hostID int64

type scalarReceiver struct {
	x, y  float64
	count NamedCount
	label hostLabel
	flag  hostFlag
	id    hostID
}

func scalarCommandTarget(v any) *scalarReceiver { return v.(*scalarReceiver) }

func (r *scalarReceiver) move(x, y float64)                { r.x, r.y = x, y }
func (r *scalarReceiver) effect(k NamedCount, x hostRatio) { r.count, r.x = k, float64(x) }
func (r *scalarReceiver) update(l hostLabel, ok hostFlag, id hostID) {
	r.label, r.flag, r.id = l, ok, id
}
func (r *scalarReceiver) text() hostLabel  { return r.label }
func (r *scalarReceiver) ratio() hostRatio { return hostRatio(r.x) }
func (r *scalarReceiver) set(x hostRatio)  { r.x = float64(x) }

func BenchmarkScalarAdapters(b *testing.B) {
	r := &scalarReceiver{x: 0.75, label: "typed"}
	for _, tc := range []struct {
		name    string
		binding any
		args    []Slot
	}{
		{"Pair", BindCommand2(scalarCommandTarget, (*scalarReceiver).move), []Slot{vm.Number(1.5), vm.Number(3.25)}},
		{"NamedPair", BindCommand2(scalarCommandTarget, (*scalarReceiver).effect), []Slot{vm.Integer(11), vm.Number(1.5)}},
		{"NamedTriple", BindCommand3(scalarCommandTarget, (*scalarReceiver).update), []Slot{vm.Str("storage"), vm.Boolean(true), vm.Integer(-500)}},
		{"NamedText", BindGetter(scalarCommandTarget, (*scalarReceiver).text), nil},
		{"NamedRatio", BindGetter(scalarCommandTarget, (*scalarReceiver).ratio), nil},
		{"NamedSet", BindCommandArg(scalarCommandTarget, (*scalarReceiver).set), []Slot{vm.Number(1.5)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			h, err := BindNative(tc.name, tc.binding)
			if err != nil {
				b.Fatal(err)
			}
			regs := append([]Slot{{}, {X: r}}, tc.args...)
			b.ReportAllocs()
			for b.Loop() {
				h.Call(regs, 0, 1, 2)
			}
		})
	}
}

func TestScalarRegisterABI(t *testing.T) {
	checkScalarABI(t, NamedCount(math.MinInt), vm.Integer(math.MinInt))
	checkScalarABI(t, hostID(-123456), vm.Integer(-123456))
	checkScalarABI(t, hostFlag(true), vm.Boolean(true))
	checkScalarABI(t, hostFlag(false), vm.Boolean(false))
	checkScalarABI(t, hostLabel(""), vm.Str(""))
	word := strings.Repeat("字段", 75)
	checkScalarABI(t, hostLabel(word), vm.Str(word))
	for _, bits := range []uint64{0x8000000000000000, 0x7ff8000000000042, 0xbff0000000000000} {
		x := math.Float64frombits(bits)
		checkScalarABI(t, hostRatio(x), vm.Number(x))
	}
}

func checkScalarABI[T HostScalar](t *testing.T, want T, s Slot) {
	t.Helper()
	target := new(T)
	resolve := func(v any) *T { return v.(*T) }
	set, err := BindNative("set", BindCommandArg(resolve, func(p *T, x T) { *p = x }))
	if err != nil {
		t.Fatal(err)
	}
	get, err := BindNative("get", BindGetter(resolve, func(p *T) T { return *p }))
	if err != nil {
		t.Fatal(err)
	}
	regs := []Slot{s, {X: target}, vm.Str("old")}
	set.Call(regs, 0, 1, 0)
	get.Call(regs, 2, 1, 0)
	if set.Native.In(1) != get.Native.Out(0) || set.Native.In(1).PkgPath() != "" {
		t.Fatal("inconsistent scalar ABI", set.Native, get.Native)
	}
	got := regs[2]
	switch x := any(*target).(type) {
	case hostRatio:
		wantBits := math.Float64bits(s.Float())
		if math.Float64bits(float64(x)) != wantBits || math.Float64bits(got.Float()) != wantBits {
			t.Fatal(*target, got)
		}
	case hostLabel:
		if *target != want || got.Text() != string(x) {
			t.Fatal(*target, got)
		}
	case hostFlag:
		if *target != want || got.Bool() != bool(x) {
			t.Fatal(*target, got)
		}
	default:
		if *target != want || got.I != s.I || got.X != nil {
			t.Fatal(*target, got)
		}
	}
}
