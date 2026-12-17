package spxscript

import (
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

func TestLower(t *testing.T) {
	src := `var IXEvent0 int
func travel(n int) {
	for i := 0; i < n; i++ {
		if x := rand(-4, 6); x < 0 {
			turn -x
		} else {
			Camera.setXYpos x, rand(2, 3)
		}
		waitNextFrame
	}
}
onStart => { travel 3; wait 0.25s }
onKey KeyA, => { IXEvent0++; say IXEvent0, 0.5 }
onMsg "a\"b", => { say("message") }
onStart => { IXEvent0 = 1 }
`
	want := []Event{
		{"onStart", "", "IXEvent1"},
		{"onKey", "KeyA", "IXEvent2"},
		{"onMsg", "a\"b", "IXEvent3"},
		{"onStart", "", "IXEvent4"},
	}
	out, events, err := Lower("actor.spx", src)
	if err != nil || !slices.Equal(events, want) {
		t.Fatalf("got %v, %v", events, err)
	}
	if strings.Count(out, "\n") != strings.Count(src, "\n") {
		t.Fatalf("line count changed:\n%s", out)
	}
	formatted, err := format.Source([]byte(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, needle := range []string{
		"for i := 0; i < n; i++", "if x := rand(-4, 6); x < 0",
		"turn(-x)", "Camera.setXYpos(x, rand(2, 3))", "waitNextFrame()",
		"travel(3)", "wait(0.25)", "IXEvent0++", "say(IXEvent0, 0.5)",
		`say("message")`, "IXEvent0 = 1",
	} {
		if !strings.Contains(string(formatted), needle) {
			t.Errorf("missing %q in\n%s", needle, formatted)
		}
	}
}

func TestCommentsAndStrings(t *testing.T) {
	src := "\uFEFF// onStart => { nope }\r\nonMsg `a\r\nb`, =>\n{\n" +
		"say /* } */ `x\r\n=> {{` // )\n" +
		"waitNextFrame /* ;\n{ */ say \"//not a comment\"\n}"
	out, events, err := Lower("a.spx", src)
	if err != nil || len(events) != 1 || events[0].Key != "a\nb" {
		t.Fatalf("got %v, %v", events, err)
	}
	if !strings.Contains(out, "`x\r\n=> {{`) // )") || !strings.Contains(out, "waitNextFrame()") {
		t.Fatal(out)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "a.spx", out, 0); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestBadSyntax(t *testing.T) {
	for _, src := range []string{
		"foo 1", "onStart", "onKey KeyA => {}", "onMsg 1, => {}",
		"onCond count > 3, => {}", "onClick => {", "onStart => { x(] }",
		"onMsg \"unterminated", "onStart = > {}",
		"onStart => { move 12, speed = 3 }",
	} {
		_, _, err := Lower("broken.spx", "\n"+src)
		if err == nil || !strings.Contains(err.Error(), "broken.spx:2:") {
			t.Errorf("%q: %v", src, err)
		}
	}
}
