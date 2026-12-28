package libcall

import (
	"reflect"
	"runtime"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Use the target toolchain's complete public layout, including the GC
// history and size classes. Keep script pointers out of the native call.
func ReadMemStats(addr *Slot) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	storage.Store(addr, Slot{X: memoryRecord(reflect.ValueOf(&stats).Elem())})
}

// Values are copied into the same record and array storage as literals.
// A previously obtained slice of a history array must observe the update.
func memoryRecord(v reflect.Value) storage.Fields {
	out := make(storage.Fields, v.NumField())
	for i := range out {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.Uint64, reflect.Uint32:
			out[i].I = int(f.Uint())
		case reflect.Bool:
			out[i].PutBool(f.Bool())
		case reflect.Float64:
			out[i].PutFloat(f.Float())
		case reflect.Array:
			if f.Type().Elem().Kind() == reflect.Uint64 {
				out[i].X = f.Slice(0, f.Len()).Interface()
				continue
			}
			list := make([]Slot, f.Len())
			for j := range list {
				list[j].X = memoryRecord(f.Index(j))
			}
			out[i].X = list
		default:
			panic("unsupported runtime.MemStats field: " + f.Type().String())
		}
	}
	return out
}
