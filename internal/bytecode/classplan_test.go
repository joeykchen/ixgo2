package bytecode

import "testing"

func TestClassPlanLookupAndValidation(t *testing.T) {
	plan := &ClassPlan{
		Root:   Class{Name: "Project"},
		Works:  []Class{{Name: "Sprite", Fields: []ClassField{{Name: "score"}}}},
		Groups: []ClassGroup{{Field: "Sprites", Class: "Sprite"}},
	}
	if got, ok := plan.FindClass("Sprite"); !ok || got.Fields[0].Name != "score" {
		t.Fatalf("class lookup = %#v, %v", got, ok)
	}
	if got, ok := plan.FindGroup("Sprites"); !ok || got.Class != "Sprite" {
		t.Fatalf("group lookup = %#v, %v", got, ok)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	plan.Groups[0].Class = "Missing"
	if err := plan.Validate(); err == nil {
		t.Fatal("accepted a group with an unknown class")
	}
}
