package upstream

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

func constantOperand(typ string, unary bool, n int) string {
	base := strings.TrimPrefix(strings.TrimPrefix(typ, "C"), "U")
	v := fmt.Sprint(n)
	switch base {
	case "string":
		v = fmt.Sprintf("%q", v)
	case "bool":
		v = fmt.Sprint(n == 7 || unary)
	case "float32", "float64":
		if unary {
			v = "3.5"
		}
	case "complex64", "complex128":
		if unary {
			v = "3+2i"
		} else {
			v += "+1i"
		}
	}
	return typ + "(" + v + ")"
}

func TestReplayConstantMatrix(t *testing.T) {
	for _, tc := range []struct {
		test                  string
		loops, count, results int
	}{
		{"TestUnaryDescriptionConstantSpecializations", 1, 54, 2},
		{"TestBinaryDescriptionConstantSpecializations", 2, 940, 4},
	} {
		t.Run(tc.test, func(t *testing.T) {
			src := operatorMatrix(t, tc.test, tc.loops)
			file, err := parser.ParseFile(token.NewFileSet(), "program.go", src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			var probe strings.Builder
			probe.WriteString("package main\n")
			for _, d := range file.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				writeConstantProbe(t, &probe, fn)
				names = append(names, "Probe"+fn.Name.Name)
			}
			if len(names) != tc.count {
				t.Fatal("entry count", len(names))
			}
			files := map[string]string{"program.go": src, "probe.go": probe.String()}
			checkMatrix(t, files, names, tc.results)
		})
	}
}

// Call the original variable form first, then vary which operands are
// typed constants in a companion file. The reference sees identical Go.
func writeConstantProbe(t *testing.T, probe *strings.Builder, fn *ast.FuncDecl) {
	t.Helper()
	name := fn.Name.Name

	fields := fn.Type.Params.List
	expr := fn.Body.List[0].(*ast.ReturnStmt).Results[0]
	left := types.ExprString(fields[0].Type)
	switch op := expr.(type) {
	case *ast.UnaryExpr:
		a := constantOperand(left, true, 3)
		operand := a
		// Constant unsigned negation is invalid Go. Exercise the dynamic wrap twice.
		if strings.HasPrefix(strings.TrimPrefix(left, "U"), "uint") && op.Op == token.SUB {
			operand = "x"
		}
		fmt.Fprintf(probe, "func Probe%s()(any,any){x:=%s;return %s(x),%s%s}\n", name, a, name, op.Op, operand)
	case *ast.BinaryExpr:
		right := types.ExprString(fields[len(fields)-1].Type)
		a, b := constantOperand(left, false, 7), constantOperand(right, false, 3)
		fmt.Fprintf(probe, "func Probe%s()(any,any,any,any){x,y:=%s,%s;return %s(x,y),%s %s y,x %s %s,%s %s %s}\n", name, a, b, name, a, op.Op, op.Op, b, a, op.Op, b)
	default:
		t.Fatalf("unexpected %T", expr)
	}
}
