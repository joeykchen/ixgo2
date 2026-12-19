package upstream

import (
	"testing"

	"github.com/goplus/xgo/tpl"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const tplPkg = "github.com/goplus/xgo/tpl"

// Keep script closures in the interpreter. The native TPL compiler only
// returns matched literals, never an executable callback or script pointer.
func compileGrammar(v any) any {
	a := v.([]any)
	c, err := tpl.NewEx(a[0], a[1].(string), a[2].(int), a[3].(int), a[4].(string), func(self []any) any {
		return tpl.ListOp(self, func(v any) string { return v.(*tpl.Token).Lit })
	})
	return []any{&c, err}
}

func parseList(v any) any {
	a := v.([]any)
	out, err := a[0].(*tpl.Compiler).ParseExpr(a[1].(string), nil)
	return []any{out, err}
}

// Only a single list production and Token.Lit are used by this fixture.
const grammarSource = `package tpl
import "matcher"
type Config struct{}
type Token struct{ Lit string }
type Compiler struct{ grammar any; reduce func([]any)any }
func NewEx(src any,filename string,line,col int,params ...any)(Compiler,error){
 if len(params)!=2 {panic("expected one list production")}
 result:=matcher.Compile([]any{src,filename,line,col,params[0]}).([]any)
 if result[1]!=nil{return Compiler{},result[1].(error)}
 return Compiler{result[0],params[1].(func([]any)any)},nil
}
func(c *Compiler) ParseExpr(expr string,conf *Config)(any,error){
 if conf!=nil{panic("unexpected configuration")}
 out:=matcher.Parse([]any{c.grammar,expr}).([]any)
 if out[1]!=nil{return nil,out[1].(error)}
 items:=out[0].([]string)
 tokens:=make([]any,len(items))
 for i,lit:=range items {tokens[i]=&Token{lit}}
 return c.reduce(tokens),nil
}
` + listOperation

const listOperation = `func ListOp[T any](items []any,fn func(any)T)[]T{
 out:=make([]T,len(items))
 for i,v:=range items{out[i]=fn(v)}
 return out
}
`

func bindTpl(h ixgo2.Bindings) {
	bindErrorWrap(h)
	h["matcher.Compile"], h["matcher.Parse"] = compileGrammar, parseList
	h[tplPkg] = sourceFiles([]string{grammarSource})
}

func TestReplayTPLList(t *testing.T) {
	checkMainOutput(t, gshTests, "tplGo", "[1 2 3]\n")
}
