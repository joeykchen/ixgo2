//go:build go1.27

package upstream

import (
	_ "embed"

	_ "github.com/goplus/ixgo/pkg/encoding/json/jsontext"
	_ "github.com/goplus/ixgo/pkg/encoding/json/v2"
	_ "github.com/goplus/ixgo/pkg/hash/maphash"
	_ "github.com/goplus/ixgo/pkg/math/rand/v2"
	"github.com/joeykchen/ixgo2/stdlib/json"
)

//go:embed testdata/required_go127.txt
var requiredGo127 string

func init() {
	required += "\n" + requiredGo127
	patchBindings["encoding/json/jsontext"] = json.Bindings
	patchBindings["encoding/json/v2"] = json.Bindings
}
