package engine

import (
	"fmt"
	"testing"
)

func TestMethodListIndex(t *testing.T) {
	methods := methodList{
		{Name: "Alpha"},
		{Name: "Bravo"},
		{Name: "Charlie"},
		{Name: "Delta"},
		{Name: "Echo"},
	}
	for _, test := range []struct {
		name string
		want int
	}{
		{name: "", want: -1},
		{name: "Alpha", want: 0},
		{name: "Charlie", want: 2},
		{name: "Echo", want: 4},
		{name: "Aaron", want: -1},
		{name: "DeltaX", want: -1},
		{name: "Zulu", want: -1},
	} {
		if got := methods.index(test.name); got != test.want {
			t.Errorf("index(%q) = %d, want %d", test.name, got, test.want)
		}
	}
}

func TestMethodListIndexEmpty(t *testing.T) {
	if got := (methodList{}).index("missing"); got != -1 {
		t.Fatalf("empty index = %d, want -1", got)
	}
}

func TestMethodListFind(t *testing.T) {
	methods := methodList{{Name: "Alpha"}, {Name: "Bravo"}}
	method, index := methods.find("Bravo")
	if method == nil || method.Name != "Bravo" || index != 1 {
		t.Fatalf("find(Bravo) = (%v, %d)", method, index)
	}
	if method, index := methods.find("missing"); method != nil || index != -1 {
		t.Fatalf("find(missing) = (%v, %d), want (nil, -1)", method, index)
	}
}

func TestMethodListIndexReturnsFirstDuplicate(t *testing.T) {
	methods := methodList{{Name: "Alpha"}, {Name: "Bravo"}, {Name: "Bravo"}, {Name: "Charlie"}}
	if got := methods.index("Bravo"); got != 1 {
		t.Fatalf("duplicate index = %d, want first match at 1", got)
	}
}

func BenchmarkMethodListIndex(b *testing.B) {
	methods := make(methodList, 64)
	for i := range methods {
		methods[i].Name = fmt.Sprintf("Method%02d", i)
	}
	for _, test := range []struct {
		name string
		want int
	}{
		{name: "Method00", want: 0},
		{name: "Method31", want: 31},
		{name: "Method63", want: 63},
		{name: "Missing", want: -1},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if got := methods.index(test.name); got != test.want {
					b.Fatalf("index(%q) = %d, want %d", test.name, got, test.want)
				}
			}
		})
	}
}
