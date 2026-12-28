// Command objects binds an existing customer's ledger to a Go script.
package main

import (
	"fmt"
	"log"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/examples/autobind/ledger"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

//go:generate go run ../../cmd/ixgo2gen api -require bindings.json -o bindings_gen.go

type customer struct{ book ledger.Ledger }

// The generated Credit adapter resolves the receiver on each call.
func bookOf(owner any) *ledger.Ledger { return &owner.(*customer).book }

const script = `package main

import "github.com/joeykchen/ixgo2/examples/autobind/ledger"

type Invoice struct{ ledger.Ledger }
var invoice Invoice

func Attach(owner any) { invoice.XgoAttach(owner) }
func Bill(hours int)   { invoice.Credit(ledger.Cost(hours, ledger.HourlyRate)) }
`

func open(p *ixgo2.Program, owner *customer) (*ixgo2.Func, error) {
	i, err := p.New()
	if err != nil {
		return nil, err
	}
	attach, err := i.Bind("Attach")
	if err != nil {
		return nil, err
	}
	if _, err := attach.Call(ixgo2.Any(owner)); err != nil {
		return nil, err
	}
	return i.Bind("Bill")
}

func main() {
	p, err := compiler.Compile("invoice.go", script, Bindings())
	if err != nil {
		log.Fatal(err)
	}
	client := new(customer)
	bill, err := open(p, client)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := bill.Call(ixgo2.Int(6)); err != nil {
		log.Fatal(err)
	}
	fmt.Println(client.book.Total)
}
