//go:build instruction && ixgo_main

package baseline

import (
	"bytes"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo2/bench/workload"
)

// The pinned release uses a different bytecode export API.
func init() { frameMode |= ixgo.EnableBytecodeDispatch }

func BenchmarkReload(b *testing.B) {
	i, err := ixgo.NewContext(frameMode).LoadInterp("frame.go", workload.Numeric)
	if err != nil {
		b.Fatal(err)
	}
	image, err := ixgo.ExportBytecode(i)
	if err != nil {
		b.Fatal(err)
	}
	data, err := image.MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	i.UnsafeRelease()
	benchmarkStart(b, func() (*ixgo.Interp, error) {
		return ixgo.NewContext(frameMode).LoadBytecode(bytes.NewReader(data), true)
	})
}
