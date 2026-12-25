package libcall

import (
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

var Strings = map[string]Adapter{
	"newReplacer": Func[func([]string) any](func(r []Slot, d, x, _ uint16) {
		r[d] = Slot{X: strings.NewReplacer(vm.SliceArg[string](&r[x])...)}
	}),
	"replace": Func[func(any, string) string](func(r []Slot, d, x, y uint16) {
		r[d] = Slot{Text: r[x].X.(*strings.Replacer).Replace(r[y].Text)}
	}),
}

var Embed = map[string]Adapter{"readFile": Func[func(any, string) ([]byte, error)](readEmbeddedFile)}

func readEmbeddedFile(r []Slot, d, x, y uint16) {
	tree, _ := r[x].X.(*storage.EmbeddedFS)
	data, err := tree.ReadFile(r[y].Text)
	if err != nil {
		r[d], r[d+1] = Slot{}, Slot{X: err}
		return
	}
	r[d], r[d+1] = Slot{X: data}, Slot{}
}
