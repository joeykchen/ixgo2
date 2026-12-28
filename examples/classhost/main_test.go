package main

import (
	"testing"

	player "github.com/joeykchen/ixgo2/examples/classhost/internal/host/runtime"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestQueue(t *testing.T) {
	app, err := compile()
	if err != nil {
		t.Fatal(err)
	}
	publisher := player.NewPublisher()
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
