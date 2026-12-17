package agenthome

import (
	"strings"
	"testing"
)

func sectionNames(in PromptInput) []string {
	var names []string
	for _, section := range BuildSections(in) {
		names = append(names, section.Name)
	}
	return names
}

// REQ-DTL-003: an empty DeferredTools list adds no section.
func TestDeferredToolsEmptyAddsNoSection(t *testing.T) {
	if got := Build(PromptInput{Agent: "lead"}); strings.Contains(got, "# Deferred tools") {
		t.Fatalf("empty deferred tools must add no section:\n%s", got)
	}
	for _, name := range sectionNames(PromptInput{Agent: "lead"}) {
		if name == SectionDeferredTools {
			t.Fatal("empty deferred tools must add no section")
		}
	}
}

// REQ-DTL-003: names are grouped by server, servers and names sorted, and no
// schema is part of the section.
func TestDeferredToolsGroupingAndSorting(t *testing.T) {
	in := PromptInput{
		Agent: "lead",
		DeferredTools: []string{
			"mcp__kerjan__b",
			"mcp__dbx__z",
			"mcp__kerjan__a",
			"mcp__dbx__a",
		},
	}
	got := Build(in)
	want := "# Deferred tools\n" +
		"These tools are deferred: the prompt lists only their names, not their schemas.\n" +
		"Call tool_search once with select:<name1>,<name2> (or keywords) to load only the exact tools you need.\n" +
		"You can also call a deferred tool directly by its name.\n" +
		"dbx: mcp__dbx__a, mcp__dbx__z\n" +
		"kerjan: mcp__kerjan__a, mcp__kerjan__b"
	if !strings.Contains(got, want) {
		t.Fatalf("deferred tools section:\n%s\n--- want:\n%s", got, want)
	}
	if strings.Contains(got, "input_schema") || strings.Contains(got, "Input schema") {
		t.Fatalf("deferred tools section must carry no schema:\n%s", got)
	}
}

// Built-in deferred tools render under "built-in:" alongside MCP server groups,
// secret_request carries its safety reminder, and blank names are skipped.
func TestDeferredToolsBuiltinsAndBlankNames(t *testing.T) {
	got := Build(PromptInput{Agent: "lead", DeferredTools: []string{"", "  ", "workflow", "calendar", "secret_request", "mcp__kerjan__a"}})
	for _, want := range []string{
		"built-in: calendar, secret_request, workflow",
		"kerjan: mcp__kerjan__a",
		"Never ask the owner to paste API keys, tokens, or passwords in chat; load and use secret_request instead.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(Build(PromptInput{Agent: "lead", DeferredTools: []string{"", "   "}}), "# Deferred tools") {
		t.Fatal("blank-only deferred tools must not render")
	}
}

// Shared prefix order: blockers, tool_notes, deferred_tools precede persona.
func TestDeferredToolsSectionOrder(t *testing.T) {
	in := PromptInput{
		Agent:         "lead",
		Persona:       "You lead.",
		ToolNotes:     []ToolNote{{Name: "bash", Text: "note"}},
		DeferredTools: []string{"mcp__kerjan__a"},
	}
	names := strings.Join(sectionNames(in), ",")
	want := SectionBlockers + "," + SectionToolNotes + "," + SectionDeferredTools + "," + SectionPersona
	if !strings.Contains(names, want) {
		t.Fatalf("section order = %s, want %s", names, want)
	}
}
