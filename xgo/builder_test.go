package xgo_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"go/types"
	"io/fs"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestBuilderEditor(t *testing.T) {
	type script struct{ code *ixgo2.Program }
	var creates, wraps int
	b := xgo.Builder[*script]{
		NewHost: func() xgo.Host { creates++; return xgo.Host{} },
		Wrap:    func(p *ixgo2.Program) *script { wraps++; return &script{p} },
	}
	files := map[string][]byte{"main.xgo": []byte("record 1")}
	var seen []int
	options := []xgo.Option{xgo.WithBindings(func(b ixgo2.Bindings) {
		b["record"] = func(n int) { seen = append(seen, n) }
	}), func(h *xgo.Host) error {
		h.OnSource = func(*xgofront.Source, *types.Info) error {
			files["main.xgo"][7] = '2' // Edit after parsing.
			return nil
		}
		return nil
	}}
	editor := b.NewEditor(options...)
	options[0] = nil
	compile := func() *script {
		t.Helper()
		p, err := editor.Compile(files)
		if err != nil {
			t.Fatal(err)
		}
		checkMain(t)(p.code, nil)
		return p
	}
	first := compile()
	if editor.Matches(files) {
		t.Fatal("matcher captured a later edit")
	}
	second := compile()
	files["assets/logo"] = []byte("new")
	if first == second || compile() != second || wraps != 2 {
		t.Fatal("editor ignored a source edit or rewrapped an asset-only edit")
	}
	if p, err := b.NewEditor().Compile(files); err == nil || p != nil {
		t.Fatal("registration escaped its editor")
	}
	files["invalid.xgo"] = []byte("invalid(")
	if p, err := editor.Compile(files); err == nil || p != nil {
		t.Fatal("accepted a failed edit")
	}
	delete(files, "invalid.xgo")
	if editor.Matches(files) || compile() == second || creates != 1 || wraps != 3 || fmt.Sprint(seen) != "[1 2 2 2]" {
		t.Fatal(creates, wraps, seen)
	}
}

func TestBuilderRelease(t *testing.T) {
	h, _ := workflow(t)
	b := xgo.Builder[*ixgo2.Program]{NewHost: func() xgo.Host { return h }, Wrap: func(p *ixgo2.Program) *ixgo2.Program { return p }}
	const main = "if amount != 42 { panic(amount) }"
	const extra = "//go:build report\n\npackage main\nconst amount = 42"
	files := fstest.MapFS{
		"main.xgo": {Data: []byte(main)}, "amount.go": {Data: []byte(extra)},
		"file_test.go": {Data: []byte("bad")}, "assets/icon": {Data: []byte("bad")},
	}
	sources, err := b.ReadFiles(files)
	if err != nil || len(sources) != 1 || string(sources["main.xgo"]) != main {
		t.Fatal(sources, err)
	}
	before := fmt.Sprintf("%x", sha256.Sum256(h.Frontend.API))
	opt := func(private *xgo.Host) error {
		private.Options.BuildTags = []string{"report"}
		private.OnSource = func(*xgofront.Source, *types.Info) error {
			private.Frontend.API[0] ^= 1
			return nil
		}
		return nil
	}
	target := ixgo2.Host{Entries: []string{"main"}}
	input, err := xgo.Publish(&b, files, target, opt)
	checkMain(t)(input.Linked, err)
	checkMain(t)(target.Load(input.Data, input.Manifest))
	list := fmt.Sprintf("\"amount.go\" %x\n\"main.xgo\" %x\n", sha256.Sum256([]byte(extra)), sha256.Sum256([]byte(main)))
	if input.SourceSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(list))) || input.APISHA256 != before {
		t.Fatal(input)
	}
	if fmt.Sprintf("%x", sha256.Sum256(h.Frontend.API)) != before {
		t.Fatal("source hook modified shared archive")
	}
	checkMain(t)(b.Open(files, opt))
	if failed, err := xgo.Publish(&b, files, target); err == nil || failed.Linked != nil || failed.Data != nil || failed.SourceSHA256 != "" || failed.APISHA256 != "" {
		t.Fatal("leaked build tags or returned fingerprints on error", input, err)
	}
}

func TestBuilderConcurrentOptions(t *testing.T) {
	var created atomic.Int32
	b := xgo.Builder[*ixgo2.Program]{
		NewHost: func() xgo.Host { created.Add(1); return xgo.Host{} },
		Wrap:    func(p *ixgo2.Program) *ixgo2.Program { return p },
	}
	var wg sync.WaitGroup
	for n := range 8 {
		wg.Go(func() {
			opt := xgo.WithBindings(func(b ixgo2.Bindings) { b["value"] = func() int { return n } })
			src := fmt.Sprintf("if value() != %d { panic(value()) }", n)
			p, err := b.Compile(map[string][]byte{"main.xgo": []byte(src)}, opt)
			if err != nil {
				t.Error(err)
				return
			}
			if status, err := p.RunMain(); status != 0 || err != nil {
				t.Error(status, err)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatal("builder recreated its host", created.Load())
	}
}

func TestBuilderErrors(t *testing.T) {
	var b xgo.Builder[int]
	if _, err := b.Compile(nil); err == nil {
		t.Fatal("accepted empty builder")
	}
	b.NewHost = func() xgo.Host { return xgo.Host{} }
	b.Wrap = func(*ixgo2.Program) int { t.Fatal("wrapped rejected source"); return 1 }
	b.Check = func(map[string][]byte) error { return fs.ErrPermission }
	if _, err := b.Compile(nil); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := b.Open(nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	register := func(*xgo.Host) error { t.Fatal("ran invalid registration"); return nil }
	for _, opt := range []xgo.Option{nil, xgo.WithBindings(nil), xgo.WithClassImport("main.flow", "!", "lib", register),
		xgo.WithClassImport("main.flow", "", "", register), xgo.WithClassImport("main.flow", "", "lib", nil)} {
		if h, err := (xgo.Host{}).With(opt); h != nil || err == nil {
			t.Fatal("invalid option", h)
		}
	}
}

func TestClassImportRollback(t *testing.T) {
	h, _ := workflow(t)
	const file = "main.flow"
	if err := xgo.WithExtensions(file, testExtension("example.org/first").As("tools"))(&h); err != nil {
		t.Fatal(err)
	}
	const key = "example.org/second"
	before := h.Frontend.API[0]
	register := func(next *xgo.Host) error {
		if next != &h {
			t.Fatal("registration received a different host")
		}
		next.Bindings[key] = 1
		return nil
	}
	check := func() {
		t.Helper()
		if _, ok := h.Bindings[key]; ok || h.Frontend.API[0] != before {
			t.Fatal("failed registration modified the host")
		}
	}
	if err := xgo.WithClassImport(file, "tools", key, register)(&h); err == nil {
		t.Fatal("accepted conflicting alias")
	}
	check()
	failed := func(next *xgo.Host) error {
		next.Frontend.API[0] ^= 1
		return fs.ErrInvalid
	}
	if err := xgo.WithClassImport(file, "other", key, failed)(&h); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	check()
	func() {
		defer func() {
			if recover() != fs.ErrInvalid {
				t.Fatal("lost registration panic")
			}
		}()
		xgo.WithClassImport(file, "other", key, func(next *xgo.Host) error { panic(failed(next)) })(&h)
	}()
	check()
	if err := xgo.WithClassImport(file, "other", key, register)(&h); err != nil || h.Bindings[key] != 1 {
		t.Fatal("failed to commit extension", err)
	}
}

func TestBuilderClassOptions(t *testing.T) {
	base, _ := workflow(t)
	b := xgo.Builder[*ixgo2.Program]{NewHost: func() xgo.Host { return base }, Wrap: func(p *ixgo2.Program) *ixgo2.Program { return p }}
	spec := testExtension("example.org/reports/v2")
	files := map[string][]byte{"main.flow": []byte("report lib.Double(21)")}
	var got int
	record := xgo.WithBindings(func(b ixgo2.Bindings) {
		b["report"] = func(n int) { got = n }
	})
	checkMain(t)(b.Compile(files, record, xgo.WithExtensions("main.flow", spec)))
	if got != 42 {
		t.Fatal(got)
	}
	if _, err := b.Compile(files, record); err == nil {
		t.Fatal("extension leaked into the next build")
	}
}

func TestPublishSelectsPlayerTarget(t *testing.T) {
	b := xgo.Builder[*ixgo2.Program]{
		NewHost: func() xgo.Host { return xgo.Host{} },
		Wrap:    func(*ixgo2.Program) *ixgo2.Program { t.Fatal("publication called Wrap"); return nil },
	}
	for target, want := range map[string]int{"linux/amd64": 7, "js/wasm": 9} {
		t.Run(target, func(t *testing.T) {
			src := fstest.MapFS{
				"main.xgo":       {Data: fmt.Appendf(nil, "if value != %d { panic(value) }", want)},
				"value_linux.go": {Data: []byte("package main\nconst value=7")},
				"value_js.go":    {Data: []byte("package main\nconst value=9")},
			}
			player := ixgo2.Host{Target: target, Entries: []string{"main"}}
			pub, err := xgo.Publish(&b, src, player)
			if err != nil || pub.Manifest.Target != target {
				t.Fatal(pub.Manifest.Target, err)
			}
			checkMain(t)(pub.Linked, nil)
		})
	}
	player := ixgo2.Host{Target: "js/wasm", Entries: []string{"main"}}
	files := fstest.MapFS{"main.xgo": {Data: []byte("println 1")}}
	if pub, err := xgo.Publish(&b, files, player, func(h *xgo.Host) error {
		h.Frontend.Target = xgofront.Target{GOOS: "linux", GOARCH: "amd64"}
		return nil
	}); err == nil || pub.Data != nil {
		t.Fatal("conflicting player target", err)
	}
	player.Target = "linux"
	if _, err := xgo.Publish(&b, files, player, func(*xgo.Host) error { t.Fatal("ran options for invalid target"); return nil }); err == nil {
		t.Fatal("invalid platform")
	}
}
