// Command classhost runs a native job queue with XGo work classes.
package main

import (
	"fmt"
	"log"

	"github.com/joeykchen/ixgo2/examples/classhost/internal/classes"
	"github.com/joeykchen/ixgo2/examples/classhost/internal/host"
	player "github.com/joeykchen/ixgo2/examples/classhost/internal/host/runtime"
	"github.com/joeykchen/ixgo2/examples/classhost/jobs"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

//go:generate go run ../../cmd/ixgo2gen host -runtime -o internal/host -classpkg internal/classes -classhooks=Job:name,clone,groups

func compile() (ixgo2.Execution, error) {
	return host.NewBuilder().Compile(map[string][]byte{
		"main.plan":  []byte("var Queue []*Batch"),
		"Batch.task": []byte("var n int = 10\nn++\nrecord n"),
	})
}

func run(app ixgo2.Execution) ([3]int, error) {
	p, err := player.Instantiate(app)
	if err != nil {
		return [3]int{}, err
	}
	p.Main()

	// A clone inherits the running task's counter.
	parent := p.Tasks["Batch"]
	child := &classes.Task{Plan: p, Class: parent.JobClassName()}
	child.JobCloneMain(parent)

	// A new queue member starts from the initial template.
	fresh := &classes.Task{Plan: p, Class: p.JobGroupClass("Queue")}
	p.JobSetGroup("Queue", []jobs.Task{fresh})
	fresh.Main()
	return [3]int{parent.Total, child.Total, fresh.Total}, nil
}

func main() {
	app, err := compile()
	if err != nil {
		log.Fatal(err)
	}
	totals, err := run(app)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(totals)
}
