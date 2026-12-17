package main

import (
	"database/sql"
	"database/sql/driver"
	"errors"
)

type Token struct{ Text string }

func (t *Token) Scan(src any) error          { t.Text = src.(string) + "!"; return nil }
func (t Token) Value() (driver.Value, error) { return t.Text, nil }

type Bad struct{}

func (Bad) Value() (driver.Value, error) { return 4, errors.New("broken") }

func FailedScanValid() bool {
	var n sql.Null[int8]
	_ = n.Scan("128")
	return n.Valid
}

func main() {
	var text sql.NullString
	if err := text.Scan([]byte("abc")); err != nil || !text.Valid || text.String != "abc" {
		panic("NullString scan")
	}
	if v, e := text.Value(); e != nil || v != "abc" {
		panic("NullString value")
	}
	if e := text.Scan(nil); e != nil || text.Valid || text.String != "" {
		panic("NullString clear")
	}
	var n sql.Null[int8]
	if v, e := n.Value(); v != nil || e != nil {
		panic("empty")
	}
	if e := n.Scan([]byte("42")); e != nil || !n.Valid || n.V != 42 {
		panic("bytes")
	}
	if v, e := n.Value(); e != nil || v != int64(42) {
		panic("driver int")
	}
	if e := n.Scan("128"); e == nil || n.V != 42 {
		panic("overflow")
	}
	if e := n.Scan(nil); e != nil || n.Valid || n.V != 0 {
		panic("clear")
	}
	var b sql.Null[bool]
	if e := b.Scan("true"); e != nil || !b.V {
		panic("bool")
	}
	if e := b.Scan(int64(3)); e == nil || !b.V {
		panic("bad bool")
	}
	var f sql.Null[float32]
	if e := f.Scan("1.25"); e != nil || f.V != 1.25 {
		panic("float")
	}
	if v, e := f.Value(); e != nil || v != float64(1.25) {
		panic("driver float")
	}
	var s sql.Null[[]byte]
	raw := []byte("yes")
	if e := s.Scan(raw); e != nil {
		panic("raw")
	}
	raw[0] = 'n'
	if string(s.V) != "yes" {
		panic("alias")
	}
	var a sql.Null[any]
	if e := a.Scan(12); e != nil || a.V != 12 {
		panic("any")
	}
	if v, e := a.Value(); e != nil || v != int64(12) {
		panic("driver any")
	}
	u := sql.Null[uint64]{V: 1 << 63, Valid: true}
	if _, e := u.Value(); e == nil {
		panic("driver overflow")
	}
	var t sql.Null[Token]
	if e := t.Scan("x"); e != nil || t.V.Text != "x!" {
		panic("scanner")
	}
	if v, e := t.Value(); e != nil || v != "x!" {
		panic("valuer")
	}
	bad := sql.Null[Bad]{Valid: true}
	if v, e := bad.Value(); e == nil || e.Error() != "broken" || v != 4 {
		panic("bad valuer")
	}
}
