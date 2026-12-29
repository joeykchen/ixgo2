package main

import (
	"os"
	"testing"

	"github.com/joeykchen/ixgo2/examples/classhost/internal/host"
	player "github.com/joeykchen/ixgo2/examples/classhost/internal/host/runtime"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/runtime/bundle"
	"github.com/joeykchen/ixgo2/xgo"
)

func TestQueue(t *testing.T) {
	app, err := host.NewBuilder().Open(queue)
	if err != nil {
		t.Fatal(err)
	}
	publisher := player.NewHost()
	image, err := ixgo2.Publish(app.Code, publisher)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := publisher.Load(image.Data, image.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	for name, program := range map[string]*ixgo2.Program{"source": app.Code, "bytecode": reloaded} {
		t.Run(name, func(t *testing.T) {
			for range 2 {
				got, err := run(ixgo2.Execution{Code: program})
				if err != nil || got != [3]int{11, 12, 11} {
					t.Fatalf("parent, clone, fresh = %v, %v", got, err)
				}
			}
		})
	}
}

func TestQueueRelease(t *testing.T) {
	spec := bundle.Spec{Name: "queue"}
	loader := spec.Loader(player.NewHost())
	dir := t.TempDir()
	pin, err := xgo.Write(host.NewBuilder(), queue, loader, xgo.ReleaseDir(dir))
	if err != nil || !bundle.ValidSHA256(pin) {
		t.Fatal(pin, err)
	}
	app, err := loader.Open(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := run(app); err != nil || got != [3]int{11, 12, 11} {
		t.Fatal(got, err)
	}
}
