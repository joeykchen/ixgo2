package upstream

import (
	"go/ast"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

func TestReplayGCChannelSafepoints(t *testing.T) {
	where := corpus.Location{Path: "interp_test.go", Test: "TestGCChannelSafepoints"}
	block := fixtureBlock(t, where.Path, where.Test)
	outer := block.List[1].(*ast.RangeStmt)
	parks := outer.X.(*ast.CompositeLit).Elts
	if len(parks) != 4 {
		t.Fatalf("expected four operations, got %d", len(parks))
	}
	// Execute the actual Sprintf and conditional Replace. The send case
	// must be matched with a receive instead of closing its channel.
	run := outer.Body.List[0].(*ast.ExprStmt).X.(*ast.CallExpr)
	body := run.Args[1].(*ast.FuncLit).Body.List
	source := generateString(t, body[:2], types.ExprString(outer.Value)+" string", "source")
	for _, v := range parks {
		park := fixtureString(t, v)
		t.Run(park, func(t *testing.T) {
			checkMain(t, &corpus.Report{}, corpus.Script{Location: where, Package: "main", Source: source(park)}, "")
		})
	}
}
