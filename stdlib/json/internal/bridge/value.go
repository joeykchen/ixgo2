//go:build go1.27

package bridge

import (
	"encoding/json/v2"

	x "github.com/joeykchen/ixgo2/runtime"
)

// Pass the data separately from the options. WithNative preserves named
// record fields on encode and writes pointer targets back on decode.
var Marshal = x.HostFunc[func(any, []any) ([]byte, error)](func(f x.CallFrame) {
	opts := native(x.HostSlice[any](f, 1))
	var data []byte
	err := f.WithNative(0, func(v any) error {
		var err error
		data, err = json.Marshal(v, opts...)
		return err
	})
	x.SetHostSlice(f, 0, data)
	f.SetError(1, err)
})

var Unmarshal = x.HostFunc[func([]byte, any, []any) error](func(f x.CallFrame) {
	data := x.HostSlice[byte](f, 0)
	opts := native(x.HostSlice[any](f, 2))
	f.SetError(0, f.WithNative(1, func(v any) error {
		return json.Unmarshal(data, v, opts...)
	}))
})
