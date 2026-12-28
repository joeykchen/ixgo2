package main

import (
	"fmt"
	"go/types"
	"strings"
)

type instanceRule struct{ path, name string }

func (g *generator) emitInstance(imp types.Importer, rule instanceRule) error {
	pkg, err := imp.Import(rule.path)
	if err != nil {
		return err
	}
	fn, ok := pkg.Scope().Lookup(rule.name).(*types.Func)
	if !ok || !fn.Exported() {
		return fmt.Errorf("expected exported package function")
	}
	sig := fn.Signature()
	params, results := slotNames(sig.Params()), slotNames(sig.Results())
	if sig.TypeParams().Len() != 0 || !directAdapter(params, results, sig.Variadic()) {
		return fmt.Errorf("expected a direct native adapter")
	}
	typ := signatureText(sig, params, resultList(results))
	key := symbolKey(pkg, rule.name)
	if err := g.claim(key); err != nil {
		return err
	}
	setter := "Set" + rule.name
	if g.reserved[setter] {
		return fmt.Errorf("duplicate setter %s", setter)
	}
	g.reserved[setter] = true
	body := "return nil"
	if g.image.Hosts == nil || g.image.Hosts[key] {
		// A plain function and an instance key share one native image ABI.
		g.contracts[key] = bindingContract{plain: true}
		variable := "ixgenInstance" + rule.name
		zeros := make([]string, len(results))
		for i, res := range results {
			zeros[i] = "*new(" + res + ")"
		}
		fmt.Fprintf(&g.wrappers, "\nvar %s=ixgo2.NewInstanceFunc(func%s{return %s})\n", variable, typ, strings.Join(zeros, ","))
		fmt.Fprintf(&g.calls, "%q:%s,\n", key, variable)
		body = "return " + variable + ".Set(i,fn)"
	}
	fmt.Fprintf(&g.wrappers, "\n// %s supplies %s to one instance.\nfunc %s(i *ixgo2.Instance, fn func%s)error{%s}\n", setter, key, setter, typ, body)
	return nil
}
