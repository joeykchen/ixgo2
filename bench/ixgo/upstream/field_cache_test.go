package upstream

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

const fieldCacheFile = "field_addr_cache_test.go"
const fieldCacheTest = "BenchmarkFieldAddrCache"

func fieldCacheProbe() probe {
	hit, miss := []x.Value{x.Bool(false)}, []x.Value{x.Bool(true)}
	return probe{name: "FieldAddr", results: 5, observe: observeFieldCache, bound: [][]x.Value{hit, miss, hit, miss}}
}

// The benchmark's main is empty. Exercise both original functions, then
// alternate the first and last owners while retaining the first field pointer.
const fieldCacheCheck = `
func Check(vary bool) (bool,bool,bool,int,int) {
    list := Receivers(vary)
    valid := len(list)==len(items)
    index := 0
    for j, v := range list {
        if vary {index=j}
        valid = valid && v==&items[index]
    }
    p := FieldAddr(list)
    same := FieldAddr(list)==p
    other := len(items)-1-index
    for j := range list {
        if j%2==0 {list[j]=&items[index]} else {list[j]=&items[other]}
    }
    q := FieldAddr(list)
    *p++
    *q += 10
    aliases := p==&items[index].value && q==&items[other].value
    return valid, same, aliases, items[index].value, items[other].value
}
`

func observeFieldCache(ref *ixgo.Interp, args []x.Value) (any, error) {
	vary := args[0].Bool()
	receivers, err := ref.RunFunc("Receivers", vary)
	if err != nil {
		return nil, err
	}
	items, ok := ref.GetVarAddr("items")
	if !ok {
		return nil, fmt.Errorf("missing items")
	}
	array, list := reflect.ValueOf(items).Elem(), reflect.ValueOf(receivers)
	if list.Len() != 128 || array.Len() != list.Len() {
		return nil, fmt.Errorf("got %d receivers, %d items", list.Len(), array.Len())
	}
	var index int
	valid := true
	for j := range list.Len() {
		if vary {
			index = j
		}
		valid = valid && list.Index(j).Equal(array.Index(index).Addr())
	}
	v, err := ref.RunFunc("FieldAddr", receivers)
	if err != nil {
		return nil, err
	}
	p := v.(*int)
	again, err := ref.RunFunc("FieldAddr", receivers)
	if err != nil {
		return nil, err
	}
	owners := [2]reflect.Value{array.Index(index), array.Index(array.Len() - 1 - index)}
	for j := range list.Len() {
		list.Index(j).Set(owners[j%2].Addr())
	}
	w, err := ref.RunFunc("FieldAddr", receivers)
	if err != nil {
		return nil, err
	}
	q := w.(*int)
	*p++
	*q += 10
	aliases := reflect.ValueOf(p).Equal(owners[0].Field(0).Addr()) && reflect.ValueOf(q).Equal(owners[1].Field(0).Addr())
	return []any{valid, again == p, aliases, *p, *q}, nil
}

func TestReplayFieldAddrCache(t *testing.T) {
	report := scanCorpus(t)
	s := mainScript(t, report, fieldCacheFile, fieldCacheTest)
	want := []string{
		"(bool:true, bool:true, bool:true, int:1, int:10)",
		"(bool:true, bool:true, bool:true, int:11, int:11)",
		"(bool:true, bool:true, bool:true, int:12, int:21)",
		"(bool:true, bool:true, bool:true, int:22, int:22)",
	}
	checkResults(t, replay(s, report), map[string][]string{"main": {"<nil>:<nil>"}, "FieldAddr": want})
	// Replay requests cached registers. Repeat the same inputs without the cache.
	plain := fieldCacheProbe().reference(s.Source, &replayFixture{test: fieldCacheTest})
	if plain.Stage != "" || !slices.Equal(plain.Values, want) {
		t.Fatalf("uncached: %+v", plain)
	}
}
