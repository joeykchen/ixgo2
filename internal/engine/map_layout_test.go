package engine

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestMapLayouts(t *testing.T) {
	for key := Integer; key <= Text; key++ {
		for _, elem := range []Kind{Integer, Floating, Boolean, Text, AnyKind} {
			kind := key<<8 | elem
			typ := reflect.MapOf(key.NativeType(), elem.NativeType())
			m := makeMapStorage(kind.MapStorage(), 1)
			if kind.NativeType() != typ || reflect.TypeOf(m.X) != typ {
				t.Fatalf("%v: layout type %v, storage %T", typ, kind.NativeType(), m.X)
			}
			mapPut(m, Slot{}, Slot{})
			if _, ok := mapLookup(m, Slot{}); !ok || mapLength(m) != 1 {
				t.Fatalf("%v: missing zero key", typ)
			}
			snapshot := reflect.ValueOf(Value{m, kind}.Interface())
			mapDelete(m, Slot{})
			if mapLength(m) != 0 || snapshot.Type() != typ || snapshot.Len() != 1 {
				t.Fatalf("%v: invalid snapshot or deletion", typ)
			}
			mapPut(m, Slot{}, Slot{})
			mapClear(m)
			if mapLength(m) != 0 {
				t.Fatalf("%v: clear left entries", typ)
			}
		}
	}
}

func TestMapLayoutFallback(t *testing.T) {
	for _, k := range []Kind{
		Void, Integer, Integer << 8, Integer<<8 | Structure, AnyKind<<8 | Integer,
		ArrayOf(Integer, int64(Integer<<8|Text)),
	} {
		if k.ScalarMap() || k.mapLayout() != nil {
			t.Fatalf("kind %#x unexpectedly selected native map storage", k)
		}
	}
}

func TestNamedHostMapIdentity(t *testing.T) {
	type scores map[string]int
	data := scores{"x": 1}
	k := Text<<8 | Integer
	m := nativeSlot(reflect.ValueOf(data), k)
	mapPut(m, vm.Str("x"), vm.Integer(2))
	if data["x"] != 2 {
		t.Fatal("host map detached on import")
	}
	out := nativeMap(m, reflect.TypeFor[scores]()).Interface().(scores)
	out["x"]++
	if v, ok := mapLookup(m, vm.Str("x")); !ok || v.I != 3 {
		t.Fatal("host map detached on export")
	}
}
