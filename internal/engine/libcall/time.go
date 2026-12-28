package libcall

import (
	"time"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TimeSlot(t time.Time) Slot {
	if t.IsZero() {
		return Slot{X: storage.Fields{{}}}
	}
	return Slot{X: storage.Fields{{X: t}}}
}

func slotTime(data Slot) time.Time {
	t, _ := data.X.(storage.Fields)[0].X.(time.Time)
	return t
}

var Time = map[string]Adapter{
	"now": Func[func() time.Time](func(r []Slot, d, _, _ uint16) { r[d] = TimeSlot(time.Now()) }),
	// No registry or helper goroutine retains timers after a call is
	// canceled. The Go runtime can reclaim unreachable channel timers.
	"tick": Func[func(time.Duration) <-chan time.Time](func(r []Slot, d, x, _ uint16) {
		r[d] = Slot{X: time.Tick(time.Duration(r[x].I))}
	}),
	"timer": Func[func(time.Duration) (<-chan time.Time, any)](func(r []Slot, d, x, _ uint16) {
		t := time.NewTimer(time.Duration(r[x].I))
		r[d], r[d+1] = Slot{X: t.C}, Slot{X: t}
	}),
	"stop": Func[func(any) bool](func(r []Slot, d, x, _ uint16) {
		r[d] = vm.Boolean(r[x].X.(*time.Timer).Stop())
	}),
	"add":      Func[func(time.Time, time.Duration) time.Time](func(r []Slot, d, x, y uint16) { r[d] = TimeSlot(slotTime(r[x]).Add(time.Duration(r[y].I))) }),
	"sub":      Func[func(time.Time, time.Time) time.Duration](func(r []Slot, d, x, y uint16) { r[d] = Slot{I: int(slotTime(r[x]).Sub(slotTime(r[y])))} }),
	"unixNano": Func[func(time.Time) int64](func(r []Slot, d, x, _ uint16) { r[d] = Slot{I: int(slotTime(r[x]).UnixNano())} }),
	"fromUnix": Func[func(int64, int64) time.Time](func(r []Slot, d, x, y uint16) { r[d] = TimeSlot(time.Unix(int64(r[x].I), int64(r[y].I))) }),
	"toUnix":   Func[func(time.Time) int64](func(r []Slot, d, x, _ uint16) { r[d] = Slot{I: int(slotTime(r[x]).Unix())} }),
	"utc":      Func[func(time.Time) time.Time](func(r []Slot, d, x, _ uint16) { r[d] = TimeSlot(slotTime(r[x]).UTC()) }),
	"parseDuration": Func[func(string) (time.Duration, error)](func(r []Slot, d, x, _ uint16) {
		v, err := time.ParseDuration(r[x].Text())
		r[d], r[d+1] = Slot{I: int(v)}, Slot{X: err}
	}),
	"showDuration": Func[func(time.Duration) string](func(r []Slot, d, x, _ uint16) {
		r[d] = vm.Str(time.Duration(r[x].I).String())
	}),
	"parse": Func[func(string, string) (time.Time, error)](func(r []Slot, d, x, y uint16) {
		t, e := time.Parse(r[x].Text(), r[y].Text())
		r[d], r[d+1] = TimeSlot(t), Slot{X: e}
	}),
	"format": Func[func(time.Time, string) string](func(r []Slot, d, x, y uint16) { r[d] = vm.Str(slotTime(r[x]).Format(r[y].Text())) }),
	"show":   Func[func(time.Time) string](func(r []Slot, d, x, _ uint16) { r[d] = vm.Str(slotTime(r[x]).String()) }),
	"date": Func[func(time.Time) (int, int, int)](func(r []Slot, d, x, _ uint16) {
		year, month, day := slotTime(r[x]).Date()
		r[d], r[d+1], r[d+2] = Slot{I: year}, Slot{I: int(month)}, Slot{I: day}
	}),
}
