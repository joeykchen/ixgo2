package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestXGoSession(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"import f \"fmt\"\nf.Println(2)\n", "2\n2 <nil>\n"},
		{"6*7\n\"hello\"\ntrue\n", "42\nhello\ntrue\n"},
		{"echo 42\nprintln(1)\n", "42\n1\n"},
		{"func print(x int) int { return x*2 }\nprint(21)\n", "42\n"},
		{"__ixgo2_input := 42\n__ixgo2_input\n", "42\n"},
		{"n:=0\nfunc next() int { n++;return n }\nvalues:=[next(),next()]\nprintln values[1]\nprintln n\n", "2\n2\n"},
		{"x := [1,2,3]\nx[1] = 42\nprintln x[1]\nx[1]\n", "42\n42\n"},
		{"n:=0\nfor i <- [1,2,3] { n+=i }\n:go\nn++\n:xgo\nprintln n\n", "7\n"},
		{"func twice(x int)int { return [x, x*2][1] }\ntwice(21)\n", "42\n"},
		{"s := [i*i for i <- [1,2,3]]\nprintln s[2]\n", "9\n"},
		{"var n=42\nprintln n\n:reset\nn:=1\nn\n", "42\n1\n"},
	} {
		var out, diag bytes.Buffer
		err := execute([]string{"repl", "-xgo"}, strings.NewReader(tc.input), &out, &diag)
		if err != nil || diag.Len() != 0 || out.String() != tc.want {
			t.Errorf("input %q result %q want %q, %v %s", tc.input, out.String(), tc.want, err, diag.String())
		}
	}
}

func TestXGoErrorDoesNotReplay(t *testing.T) {
	var out, diag bytes.Buffer
	input := "n:=42\nprintln unknown\nprintln n\n"
	err := execute([]string{"repl", "-xgo"}, strings.NewReader(input), &out, &diag)
	if err != nil || out.String() != "42\n" || !strings.Contains(diag.String(), "unknown") {
		t.Fatalf("out %q diag %q err %v", out.String(), diag.String(), err)
	}
}

// Failed lowering and failed type checking must both preserve the session.
func TestXGoImportRollback(t *testing.T) {
	var out, diag bytes.Buffer
	input := "n:=42\nn:=sprintf(\"%d\", 3)\n:source\nprintln n\n"
	err := execute([]string{"repl", "-xgo"}, strings.NewReader(input), &out, &diag)
	if err != nil || !strings.Contains(diag.String(), "redeclared") || out.String() != "package main\nvar n = 42\n42\n" {
		t.Fatalf("output %q, diagnostics %q, err %v", out.String(), diag.String(), err)
	}
}
