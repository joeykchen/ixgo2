// Command autobind runs a ledger script using generated Go bindings.
// After changing bindings.json, gox.mod or the Go API, run:
//
//	go generate ./examples/autobind
//	go run ./examples/autobind
package main

import (
	"embed"
	"fmt"
	"log"

	"github.com/joeykchen/ixgo2/examples/autobind/ledger"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

//go:generate go run ../../cmd/ixgo2gen -gox gox.mod -bind bindings.json

//go:embed api.zip
var api []byte

//go:embed main.ledger
var scripts embed.FS

const ledgerPath = "github.com/joeykchen/ixgo2/examples/autobind/ledger"

func ledgerHost(book *ledger.Ledger) xgo.Host {
	b := Bindings()
	// Attach the host's existing ledger to the root before the script runs.
	// The generated Credit adapter will use that same object.
	b[ledgerPath].(ixgo2.SourcePackage)["entry.go"] = `package ledger
func (*Ledger) Attach()
func XGot_Ledger_Main(l interface{ Attach(); MainEntry() }) {
	l.Attach()
	l.MainEntry()
}`
	b[ledgerPath+".(*Ledger).Attach"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		c.SetHandle(book)
		return ixgo2.Value{}
	})
	return xgo.Host{Bindings: b, Frontend: xgofront.Config{API: api}}
}

func run() (int, error) {
	book := new(ledger.Ledger)
	p, err := ledgerHost(book).CompileFS(scripts)
	if err != nil {
		return 0, err
	}
	i, err := p.New()
	if err != nil {
		return 0, err
	}
	_, err = i.RunMain()
	return book.Total, err
}

func main() {
	total, err := run()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(total)
}
