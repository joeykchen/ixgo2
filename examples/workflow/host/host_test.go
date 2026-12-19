package host_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/examples/workflow/host"
)

func TestMethodRegistration(t *testing.T) {
	files := map[string][]byte{
		"main.flow":     []byte("var n int\nn = seed(n)\n"),
		"Increment.job": []byte("n = increment(n)\n"),
		"Report.job":    []byte("emit n\n"),
	}
	var got []int
	h := host.Host{Emit: func(n int) { got = append(got, n) }, Methods: map[string]func(int) int{
		"Seed":      func(n int) int { return n + 20 },
		"Increment": func(n int) int { return n + 1 },
	}}
	p, err := h.Compile(files)
	if err != nil {
		t.Fatal(err)
	}
	h.Methods["Increment"] = func(n int) int { return n + 5 }
	second, err := h.Compile(files)
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Run(p); err != nil {
		t.Fatal(err)
	}
	if err = host.Run(second); err != nil {
		t.Fatal(err)
	}
	if err = host.Run(p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int{21, 25, 21}) {
		t.Fatalf("got %v", got)
	}
	delete(h.Methods, "Seed")
	if _, err = h.Compile(files); err == nil || !strings.Contains(err.Error(), "seed") {
		t.Fatalf("unregistered method error: %v", err)
	}
}

func TestInvalidMethod(t *testing.T) {
	for _, name := range []string{"private", "x;func Boom()", "Emit", "Main", "MainEntry", "XGo_Init", ""} {
		h := host.Host{Emit: func(int) {}, Methods: map[string]func(int) int{name: func(n int) int { return n }}}
		if _, err := h.Compile(map[string][]byte{"main.flow": []byte("emit 0")}); err == nil || !strings.Contains(err.Error(), "invalid workflow method") {
			t.Errorf("accepted %q: %v", name, err)
		}
	}
}

func TestFieldInitializers(t *testing.T) {
	h := host.Host{}
	var got []int
	h.Emit = func(n int) { got = append(got, n) }
	p, err := h.Compile(map[string][]byte{
		"main.flow":   []byte("var n int = 12\nemit n\n"),
		"StepOne.job": []byte("var increment int = 30\nemit n+increment\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Run(p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int{12, 42}) {
		t.Fatalf("got %v", got)
	}
}

func TestJobNamedEmit(t *testing.T) {
	var got []int
	h := host.Host{Emit: func(n int) { got = append(got, n) }}
	p, err := h.Compile(map[string][]byte{
		"main.flow": []byte("emit 1\n"),
		"Emit.job":  []byte("emit 2\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Run(p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("got %v", got)
	}
}
