package main

import (
	"os"
	"testing"

	"github.com/joeykchen/ixgo2/examples/classhost/internal/classes"
	"github.com/joeykchen/ixgo2/examples/classhost/internal/host"
	player "github.com/joeykchen/ixgo2/examples/classhost/internal/host/runtime"
	"github.com/joeykchen/ixgo2/examples/classhost/jobs"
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

func TestCloneOwnership(t *testing.T) {
	app, err := host.NewBuilder().Open(queue)
	if err != nil {
		t.Fatal(err)
	}
	start := func() *classes.Plan {
		p, err := player.Instantiate(app)
		if err != nil {
			t.Fatal(err)
		}
		p.Main()
		return p
	}
	a, b := start(), start()
	parent := a.Original("Batch")
	member := a.NewWork("Batch")
	copyOfParent := *parent
	if parent.Owner() != a || member.Owner() != a || copyOfParent.Owner() != a {
		t.Fatal("work item lost its owner")
	}
	a.JobSetGroup("Queue", []jobs.Task{member})
	member.Main()
	for _, tc := range []struct {
		name     string
		dst, src *classes.Task
	}{
		{"self", parent, parent},
		{"other project", b.NewWork("Batch"), parent},
		{"copy from other project", b.NewWork("Batch"), &copyOfParent},
		{"other class", a.NewWork("Other"), parent},
		{"original", parent, member},
		{"group member", member, parent},
		{"nil parent", member, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := tc.dst.IXGoScriptObject()
			defer func() {
				if recover() == nil || tc.dst.IXGoScriptObject() != before {
					t.Error("invalid clone was accepted or changed its target")
				}
			}()
			tc.dst.JobCloneMain(tc.src)
		})
	}
	child := a.NewWork("Batch")
	child.JobCloneMain(member)
	if child.Total != 12 || member.Total != 11 || parent.Total != 11 {
		t.Fatal("a group member should still be a usable parent")
	}
}
