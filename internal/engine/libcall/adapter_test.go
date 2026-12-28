package libcall

import (
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// A two-argument call may read nonadjacent registers and overwrite either
// of them. Reusing the result window must clear any previous error.
func TestTimeAdapterWindow(t *testing.T) {
	parse := Time["parse"]
	if parse.Signature != "func(string, string) (time.Time, error)" || parse.In != 2 || parse.Out != 2 {
		t.Fatalf("unexpected parse ABI: %+v", parse)
	}
	r := []Slot{vm.Str(time.DateOnly), {}, vm.Str("invalid"), {}}
	parse.Invoke(r, 2, 0, 2)
	if r[3].X == nil || r[2].X.(storage.Fields)[0] != (Slot{}) {
		t.Fatal(r)
	}
	r[2] = vm.Str("2001-02-03")
	parse.Invoke(r, 2, 0, 2)
	if slotTime(r[2]) != time.Date(2001, 2, 3, 0, 0, 0, 0, time.UTC) || r[3] != (Slot{}) {
		t.Fatal(r)
	}
}

func TestContextWithoutDeadline(t *testing.T) {
	r := []Slot{{}, {X: 1}, vm.Boolean(true)}
	Context["root"].Invoke(r, 0, 0, 0)
	Context["done"].Invoke(r, 1, 0, 0)
	if r[1] != (Slot{}) {
		t.Fatalf("typed nil result: %#v", r[1])
	}
	Context["deadline"].Invoke(r, 1, 0, 0)
	if r[1].X.(storage.Fields)[0] != (Slot{}) || r[2] != vm.Boolean(false) {
		t.Fatal(r)
	}
}
