package xgo_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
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

func expectHookPanic(t *testing.T, want any, call func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != want {
			t.Fatalf("panic = %v, want %v", got, want)
		}
	}()
	call()
}

func TestBuilderNewHostPanic(t *testing.T) {
	calls := 0
	b := xgo.Builder[int]{NewHost: func() xgo.Host { calls++; panic(fs.ErrPermission) }}
	dir := fstest.MapFS{"main.xgo": {Data: []byte("println 42")}}
	expectHookPanic(t, fs.ErrPermission, func() { b.ReadFiles(dir) })
	if files, err := b.ReadFiles(dir); err == nil || files != nil || calls != 1 {
		t.Fatalf("after NewHost panic: files %v, error %v, calls %d", files, err, calls)
	}
}

func TestEditorCheckOnReuse(t *testing.T) {
	var checks, options, wraps int
	b := xgo.Builder[int]{
		NewHost: func() xgo.Host { return xgo.Host{} },
		Check: func(files map[string][]byte) error {
			checks++
			switch string(files["asset"]) {
			case "":
				return fs.ErrInvalid
			case "bad":
				panic("bad asset")
			}
			return nil
		},
		Wrap: func(*ixgo2.Program) int { wraps++; return wraps },
	}
	editor := b.NewEditor(func(*xgo.Host) error { options++; return nil })
	files := map[string][]byte{"main.xgo": []byte("println 42")}
	edit := func(asset string, match bool, want int, wantErr error) {
		t.Helper()
		files["asset"] = []byte(asset)
		before := checks
		if editor.Matches(files) != match || checks != before {
			t.Fatalf("want source match %t without running Check", match)
		}
		p, err := editor.Compile(files)
		if p != want || err != wantErr || checks != before+1 || options != wraps {
			t.Fatalf("program %d, error %v, checks %d, options %d, wraps %d", p, err, checks-before, options, wraps)
		}
	}
	edit("old", false, 1, nil)
	files["_draft.xgo"] = []byte("invalid(")
	edit("new", true, 1, nil)
	edit("", true, 0, fs.ErrInvalid)
	edit("old", false, 2, nil)
	files["asset"] = []byte("bad")
	expectHookPanic(t, "bad asset", func() { editor.Compile(files) })
	edit("old", false, 3, nil)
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

func TestWriteIndependentPlayers(t *testing.T) {
	src := fstest.MapFS{"main.xgo": {Data: []byte("n := 42; _ = n")}}
	b := &xgo.Builder[string]{
		NewHost: func() xgo.Host { return xgo.Host{} },
		Wrap:    func(*ixgo2.Program) string { t.Fatal("publisher wrapped the source program"); return "" },
	}
	wraps := 0
	player := bundle.Loader[*ixgo2.Program]{
		Host: ixgo2.Host{Entries: []string{"main"}},
		Spec: bundle.Spec{Name: "task"},
		Wrap: func(p *ixgo2.Program) *ixgo2.Program { wraps++; return p },
	}
	dir := t.TempDir()
	if _, err := xgo.Write(b, src, player, xgo.ReleaseDir("")); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal("missing output directory", err)
	}
	pin, err := xgo.Write(b, src, player, xgo.ReleaseDir(dir))
	if err != nil || !bundle.ValidSHA256(pin) || wraps != 0 {
		t.Fatal(pin, wraps, err)
	}
	checkMain(t)(player.Open(os.DirFS(dir)))
	if wraps != 1 {
		t.Fatal("the player should wrap the linked program once")
	}
}

func TestWriteResourceLayout(t *testing.T) {
	b := &xgo.Builder[int]{NewHost: func() xgo.Host { return xgo.Host{} }}
	for _, name := range []string{"whole", "image", "manifest", "plan", "hidden plan"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := os.DirFS(dir)
			assets := filepath.Join(dir, "assets")
			if err := os.Mkdir(assets, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.xgo"), []byte("n := 42; _ = n"), 0600); err != nil {
				t.Fatal(err)
			}
			r := &bundle.Resources{Root: "assets", SkipHidden: true}
			host := bundle.Spec{Name: "task", Resources: r}.Loader(ixgo2.Host{Entries: []string{"main"}})
			out := xgo.ReleaseDir(dir)
			switch name {
			case "whole":
				r.Root = "."
			case "image":
				out.Image = filepath.Join(assets, bundle.BytecodeFile)
			case "manifest":
				out.Manifest = filepath.Join(assets, bundle.ManifestFile)
			case "plan":
				out.Plan = filepath.Join(assets, "plan.json")
			case "hidden plan":
				out.Plan = filepath.Join(assets, ".plan")
			}
			if name == "whole" || name == "hidden plan" {
				for range 2 {
					if _, err := xgo.Write(b, files, host, out); err != nil {
						t.Fatal(err)
					}
					app, err := host.Open(files)
					checkMain(t)(app.Code, err)
				}
				return
			}
			if pin, err := xgo.Write(b, files, host, out); pin != "" || err == nil || !strings.Contains(err.Error(), "overwrite project input") {
				t.Fatal("invalid resource layout", pin, err)
			}
			for _, p := range []string{out.Image, out.Manifest, out.Plan} {
				if _, err := os.Stat(p); p != "" && !os.IsNotExist(err) {
					t.Fatal("unexpected output", p, err)
				}
			}
		})
	}
}

func TestWriteOutputAliases(t *testing.T) {
	src := fstest.MapFS{"main.xgo": {Data: []byte("n := 42; _ = n")}}
	b := &xgo.Builder[int]{NewHost: func() xgo.Host { return xgo.Host{} }, Wrap: func(*ixgo2.Program) int { return 1 }}
	player := bundle.Spec{Name: "task"}.Loader(ixgo2.Host{Entries: []string{"main"}})
	for _, alias := range []string{"PROGRAM.IXB", "PLAN.JSON"} {
		t.Run(alias, func(t *testing.T) {
			dir := t.TempDir()
			out := xgo.ReleaseDir(dir)
			out.Plan = filepath.Join(dir, "plan.json")
			out.Manifest = filepath.Join(dir, alias)
			// Leave the aliased pair absent. An unrelated existing output
			// must keep its contents even when it comes first in write order.
			prior, upper := out.Image, "PROGRAM.IXB"
			if alias == upper {
				prior, upper = out.Plan, "PLAN.JSON"
			}
			if err := os.WriteFile(prior, []byte("prior"), 0600); err != nil {
				t.Fatal(err)
			}
			_, probe := os.Stat(filepath.Join(dir, upper))
			pin, err := xgo.Write(b, src, player, out)
			if os.IsNotExist(probe) {
				if err != nil || !bundle.ValidSHA256(pin) {
					t.Fatal("distinct outputs", pin, err)
				}
				return
			}
			if probe != nil || pin != "" || err == nil || !strings.Contains(err.Error(), "duplicate output") {
				t.Fatalf("alias accepted or unexpected error, probe=%v pin=%q err=%v", probe, pin, err)
			}
			if data, err := os.ReadFile(prior); err != nil || string(data) != "prior" {
				t.Fatalf("changed prior file %q, %v", data, err)
			}
			if _, err := os.Stat(out.Manifest); !os.IsNotExist(err) {
				t.Fatal("left a new output behind", err)
			}
		})
	}
}

func TestBuilderWithoutWrap(t *testing.T) {
	created := 0
	b := &xgo.Builder[int]{NewHost: func() xgo.Host { created++; return xgo.Host{} }}
	src := fstest.MapFS{"main.xgo": {Data: []byte("n := 42; _ = n")}}
	if _, err := b.Open(src); err == nil {
		t.Fatal("Open requires Wrap")
	}
	if _, err := b.Compile(nil); err == nil {
		t.Fatal("Compile requires Wrap")
	}
	if _, err := b.NewEditor().Compile(nil); err == nil || created != 0 {
		t.Fatal(created, err)
	}
	if _, err := b.ReadFiles(src); err != nil {
		t.Fatal(err)
	}
	l := bundle.Loader[bool]{Host: ixgo2.Host{Entries: []string{"main"}}, Spec: bundle.Spec{Name: "task"}}
	if _, err := xgo.Write(b, src, l, xgo.ReleaseDir(t.TempDir())); err != nil || created != 1 {
		t.Fatal(created, err)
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
	for _, opt := range []xgo.Option{nil, xgo.WithBindings(nil)} {
		if h, err := (xgo.Host{}).With(opt); h != nil || err == nil {
			t.Fatal("invalid option", h)
		}
	}
}

func TestPrivateHostOptions(t *testing.T) {
	h, _ := workflow(t)
	const key = "example.org/custom"
	before := h.Frontend.API[0]
	var seen *xgo.Host
	register := func(next *xgo.Host) error {
		seen = next
		next.Bindings[key] = 1
		return next.Frontend.AddClassImports("main.flow", modfile.Import{Name: "tools", Path: key})
	}
	failed := func(next *xgo.Host) error { next.Frontend.API[0] ^= 1; return fs.ErrInvalid }
	if p, err := h.With(register, failed); p != nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(p, err)
	}
	func() {
		defer func() {
			if recover() != fs.ErrInvalid {
				t.Fatal("lost registration panic")
			}
		}()
		h.With(register, func(next *xgo.Host) error { panic(failed(next)) })
	}()
	next, err := h.With(register)
	if err != nil || next != seen || next.Bindings[key] != 1 {
		t.Fatal("private host", err)
	}
	project, _, err := h.Frontend.ClassInfo("main.flow")
	if err != nil || len(project.Import) != 0 || h.Bindings[key] != nil || h.Frontend.API[0] != before {
		t.Fatal("option changed base host", err)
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
