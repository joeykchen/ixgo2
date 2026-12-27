package frontend_test

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestEmbeddedData(t *testing.T) {
	files := map[string]string{
		"assets.go": `package game
import _ "embed"
type Text string
type Octet byte
type Bytes []byte
type Alias = []uint8
//go:embed "message 1.txt"
var text Text
var (
	//go:embed payload/*.bin
	bytes Bytes
	//go:embed payload/sample.bin
	//go:embed payload/sample.bin
	also Alias
	//go:embed payload
	custom []Octet
	//go:embed empty
	blank []byte
)`,
		"code.go": `package game
var first = bytes[0]
func init(){ bytes[0]++ }
func run() string {
	if blank==nil||len(blank)!=0||first!=65||bytes[0]!=66||also[0]!=65||custom[0]!=65{panic("data")}
	bytes[0]=0
	return string(text)+string(also)
}`,
	}
	assets := fstest.MapFS{
		"message 1.txt":      {Data: []byte("hello ")},
		"payload/sample.bin": {Data: []byte("ABC")},
		"payload/_skip":      {Data: []byte("hidden")},
		"payload/.local/a":   {Data: []byte("hidden")},
		"empty":              {},
	}
	p, err := compiler.CompileFilesWithEmbed(files, nil, assets)
	if err != nil {
		t.Fatal(err)
	}
	assets["payload/sample.bin"].Data[0] = 'D'
	clear(assets)
	for range 2 {
		f := ixgotest.Func(t, p, "run")
		if got := ixgotest.Call(t, f).Text(); got != "hello ABC" {
			t.Fatal(got)
		}
	}
}

func TestEmbedPatterns(t *testing.T) {
	assets := fstest.MapFS{
		"folder/sub/a b":      {Data: []byte("file")},
		"folder/.other":       {Data: []byte("hidden")},
		"folder/child/go.mod": {Data: []byte("module child")},
	}
	for pattern, want := range map[string]string{
		"folder": "file", "folder/*/a*": "file", "`folder/sub/a b`": "file", "folder/s*/?*": "file",
		"all:folder/.other": "hidden", "folder/.other": "hidden", "folder folder/sub/*": "file",
	} {
		src := "package main\nimport _ \"embed\"\n//go:embed " + pattern + "\nvar data string"
		p, err := compiler.CompileFilesWithEmbed(map[string]string{"game.go": src}, nil, assets)
		if err != nil {
			t.Fatalf("%s: %v", pattern, err)
		}
		got, _ := ixgotest.New(t, p).Global("data")
		if got.Text() != want {
			t.Fatalf("%s: got %q, want %q", pattern, got.Text(), want)
		}
	}
}

func TestEmbedErrors(t *testing.T) {
	assets := fstest.MapFS{
		"data/a": {}, "data/_hidden": {}, "data/bad": {Mode: fs.ModeSymlink, Data: []byte("a")},
		"art/child/go.mod": {Data: []byte("module child")}, "art/child/data.txt": {},
	}
	const invalid = "package main\nimport _ \"embed\"\n//go:embed data/a\nvar data [][]byte"
	if _, err := compiler.CompileFilesWithEmbed(map[string]string{"main.go": invalid}, nil, assets); err == nil || !strings.Contains(err.Error(), "go:embed cannot apply to var of type [][]byte") {
		t.Fatalf("directive error masked by type check: %v", err)
	}
	for directive, want := range map[string]string{
		"/absolute": "invalid pattern", "../escape": "invalid pattern", "./data": "invalid pattern", "file[": "invalid pattern",
		"\"unterminated": "invalid quoted", "`data/a`b": "invalid quoted", "": "requires a pattern",
		"art/child": "different module", "art/*": "different module", "art/*/data.txt": "different module",
		"all:data": "multiple files", "data/bad": "symlink", "data/bad/*": "symlink", "data/a missing": "no matching",
	} {
		src := "package main\nimport _ \"embed\"\n//go:embed " + directive + "\nvar data string"
		_, err := compiler.CompileFilesWithEmbed(map[string]string{"main.go": src}, nil, assets)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", directive, err, want)
		}
	}
	for _, src := range []string{
		"package main\n//go:embed data/a\nvar data string",
		"package main\nimport _ \"embed\"\nfunc f(){\n//go:embed data/a\nvar data string;_=data}",
		"package main\nimport \"embed\"\ntype Other embed.FS\n//go:embed data/a\nvar data Other",
	} {
		if _, err := compiler.CompileFilesWithEmbed(map[string]string{"main.go": src}, nil, assets); err == nil {
			t.Errorf("compiled %s", src)
		}
	}
	if _, err := compiler.Compile("main.go", "package main\nimport _ \"embed\"\n//go:embed go.mod\nvar data string", nil); err == nil || !strings.Contains(err.Error(), "filesystem") {
		t.Fatalf("unexpected missing filesystem result: %v", err)
	}
}

func TestEmbedModuleBoundary(t *testing.T) {
	assets := fstest.MapFS{
		"go.mod":             {Data: []byte("module app")},
		"art/local.txt":      {Data: []byte("local")},
		"art/child/go.mod":   {Data: []byte("module child")},
		"art/child/data.txt": {Data: []byte("other")},
	}
	files := map[string]string{"main.go": `package main
import "embed"
//go:embed art
var tree embed.FS
//go:embed all:art
var all embed.FS
func run() bool {
	local, err := tree.ReadFile("art/local.txt")
	_, child := tree.ReadFile("art/child/data.txt")
	_, mod := all.ReadFile("art/child/go.mod")
	return err == nil && string(local) == "local" && child != nil && mod != nil
}`}
	p, err := compiler.CompileFilesWithEmbed(files, nil, assets)
	if err != nil {
		t.Fatal(err)
	}
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestEmbeddedFS(t *testing.T) {
	files := map[string]string{"source.go": `package game
import e "embed"
type alias = e.FS
//go:embed dir "dir/sub/a b"
var tree alias
//go:embed all:dir
var all e.FS
//go:embed dir/sub/*
var sub e.FS
var startup,_ = tree.ReadFile("dir/sub/a b")
var zero e.FS
func read(f e.FS,name string) string{
	b,err:=f.ReadFile(name)
	if err!=nil{return err.Error()}
	if b==nil{panic("nil data")}
	return string(b)
}
func run() string {
	copyFS:=tree
	f:=copyFS.ReadFile
	data,err:=f("dir/sub/a b")
	if err!=nil||copyFS!=tree||copyFS==zero{panic("copy")}
	data[0]='X'
	if read(zero,".")!="read .: is a directory"||read(tree,"dir/sub")!="read dir/sub: is a directory"{panic("dir")}
	if read(tree,"dir/_h")!="open dir/_h: file does not exist"||read(sub,"dir/empty")!="open dir/empty: file does not exist"{panic("filter")}
	if read(zero,"dir/empty")!="open dir/empty: file does not exist"||read(tree,"./dir/empty")!="open ./dir/empty: file does not exist"{panic("path")}
	if read(tree,"dir/empty")!=""||read(sub,"dir/sub/a b")!="ABC"{panic("bytes")}
	return string(startup)+read(tree,"dir/sub/a b")+read(all,"dir/_h")+read(all,"dir/.d/a")
}`}
	assets := fstest.MapFS{"dir/sub/a b": {Data: []byte("ABC")}, "dir/empty": {}, "dir/_h": {Data: []byte("1")}, "dir/.d/a": {Data: []byte("2")}}
	p, err := compiler.CompileFilesWithEmbed(files, nil, assets)
	if err != nil {
		t.Fatal(err)
	}
	assets["dir/sub/a b"].Data[0] = '!'
	clear(assets)
	for range 2 {
		f := ixgotest.Func(t, p, "run")
		for range 2 {
			if got := ixgotest.Call(t, f).Text(); got != "ABCABC12" {
				t.Fatal(got)
			}
		}
	}
}
