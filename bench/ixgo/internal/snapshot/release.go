//go:build instruction && !ixgo_main

package snapshot

import "github.com/goplus/ixgo"

var Export = (*ixgo.Interp).ExportBytecode
