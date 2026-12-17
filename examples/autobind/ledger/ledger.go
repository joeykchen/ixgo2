// Package ledger is a Go framework with no interpreter dependencies.
package ledger

const XGoPackage = true
const HourlyRate = 7

func Cost(hours, rate int) int { return hours * rate }

type Ledger struct{ Total int }

func (l *Ledger) Credit(n int) { l.Total += n }

func XGot_Ledger_Main(l interface{ MainEntry() }) { l.MainEntry() }
