// Package time exposes clock and timer operations to scripts.
package time

type Duration int64

const (
	Nanosecond  Duration = 1
	Microsecond          = 1000 * Nanosecond
	Millisecond          = 1000 * Microsecond
	Second               = 1000 * Millisecond
	Minute               = 60 * Second
	Hour                 = 60 * Minute
)

var parseDuration func(string) (Duration, error)
var showDuration func(Duration) string

func ParseDuration(s string) (Duration, error) { return parseDuration(s) }
func (d Duration) String() string              { return showDuration(d) }
func (d Duration) Nanoseconds() int64          { return int64(d) }
func (d Duration) Microseconds() int64         { return int64(d / Microsecond) }
func (d Duration) Milliseconds() int64         { return int64(d / Millisecond) }
func (d Duration) Seconds() float64            { return d.units(Second) }
func (d Duration) Minutes() float64            { return d.units(Minute) }
func (d Duration) Hours() float64              { return d.units(Hour) }

func (d Duration) units(unit Duration) float64 {
	return float64(d/unit) + float64(d%unit)/float64(unit)
}

// Avoid converting monotonic timestamps into Unix nanoseconds when measuring
// elapsed time. The representation is only interpreted by private adapters.
type Time struct{ stamp any }

var now func() Time
var add func(Time, Duration) Time
var sub func(Time, Time) Duration
var unixNano func(Time) int64

func Now() Time                    { return now() }
func After(d Duration) <-chan Time { ch, _ := timer(d); return ch }
func Tick(d Duration) <-chan Time {
	if d <= 0 {
		return nil
	}
	return tick(d)
}
func Sleep(d Duration) {
	if d > 0 {
		<-After(d)
	}
}
func Since(t Time) Duration        { return Now().Sub(t) }
func Until(t Time) Duration        { return t.Sub(Now()) }
func (t Time) Add(d Duration) Time { return add(t, d) }
func (t Time) Sub(u Time) Duration { return sub(t, u) }
func (t Time) IsZero() bool        { return t == Time{} }
func (t Time) UnixNano() int64     { return unixNano(t) }
func (t Time) Before(u Time) bool  { return t.Sub(u) < 0 }
func (t Time) After(u Time) bool   { return t.Sub(u) > 0 }
func (t Time) Equal(u Time) bool   { return t.Sub(u) == 0 }

// Timer exposes the receive channel separately from its native handle.
type Timer struct {
	C     <-chan Time
	state any
}

var tick func(Duration) <-chan Time
var timer func(Duration) (<-chan Time, any)
var stop func(any) bool

func NewTimer(d Duration) *Timer {
	ch, state := timer(d)
	return &Timer{C: ch, state: state}
}

func (t *Timer) Stop() bool {
	if t.state == nil {
		panic("time: Stop called on uninitialized Timer")
	}
	return stop(t.state)
}

const (
	Layout      = "01/02 03:04:05PM '06 -0700"
	RFC3339     = "2006-01-02T15:04:05Z07:00"
	RFC3339Nano = "2006-01-02T15:04:05.999999999Z07:00"
	DateTime    = "2006-01-02 15:04:05"
	DateOnly    = "2006-01-02"
	TimeOnly    = "15:04:05"
)

var parse func(string, string) (Time, error)
var format func(Time, string) string
var fromUnix func(int64, int64) Time
var toUnix func(Time) int64
var utc func(Time) Time
var date func(Time) (int, int, int)
var show func(Time) string

func Unix(sec, nsec int64) Time                { return fromUnix(sec, nsec) }
func Parse(layout, value string) (Time, error) { return parse(layout, value) }
func (t Time) Format(layout string) string     { return format(t, layout) }
func (t Time) String() string                  { return show(t) }
func (t Time) UTC() Time                       { return utc(t) }
func (t Time) Unix() int64                     { return toUnix(t) }
func (t Time) Year() int                       { y, _, _ := date(t); return y }
func (t Time) Day() int                        { _, _, d := date(t); return d }
