// Package snapshot records values before the next script call can mutate them.
package snapshot

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
)

// Each Frame gets the next input on the same instance. This detects
// repeated initialization and accidental loss of global or captured state.
var Inputs = []int{0, 1, 5, 2}

// Run adapts the original typed Go function without changing its signature.
func Run[T any](frame func(int) T) Results {
	var r Results
	for _, n := range Inputs {
		if err := r.Add(frame(n)); err != nil {
			panic(err)
		}
	}
	return r
}

type Results struct {
	ResultTypes []string          `json:"resultTypes,omitempty"`
	Values      []json.RawMessage `json:"values,omitempty"`
}

func (r *Results) Add(v any) error {
	kind := fmt.Sprintf("%T", v)
	switch x := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, []int, map[string]int:
	case float64:
		v = fmt.Sprintf("0x%016x", math.Float64bits(x))
	case float32:
		v = fmt.Sprintf("0x%08x", math.Float32bits(x))
	case error:
		rv := reflect.ValueOf(x)
		if rv.Kind() == reflect.Pointer && rv.IsNil() {
			v = nil
		} else {
			v = x.Error()
		}
	default:
		return fmt.Errorf("unsupported snapshot type %s", kind)
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.ResultTypes = append(r.ResultTypes, kind)
	r.Values = append(r.Values, data)
	return nil
}

func (r Results) Matches(vs ...any) bool {
	var expected Results
	for _, v := range vs {
		if expected.Add(v) != nil {
			return false
		}
	}
	return reflect.DeepEqual(r, expected)
}
