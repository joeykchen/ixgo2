// Package libcall implements private standard library adapters over VM slots.
// The engine owns calls that require an instance or a script type.
package libcall

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/vm"
)

type Slot = vm.Value

// Adapter records the serialized signature and the input and output widths.
// Only binding needs reflection. Execution calls Invoke directly.
type Adapter struct {
	Signature string
	In, Out   int
	Invoke    vm.Adapter
}

func Func[T any](invoke vm.Adapter) Adapter {
	t := reflect.TypeFor[T]()
	return Adapter{t.String(), t.NumIn(), t.NumOut(), invoke}
}

// A nil script slice can have no native value in its slot.
func sliceOf[T any](x any) []T {
	v, _ := x.([]T)
	return v
}
