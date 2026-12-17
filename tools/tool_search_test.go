package tools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// searchSpecs is a fixed deferred tool set: a unique bare name
// (create_ticket), an ambiguous one (ping on two servers), and a couple of
// distinct servers.
func searchSpecs() []core.ToolSpec {
	return []core.ToolSpec{
		{Name: "mcp__kerjan__create_ticket", Description: "Create a support ticket.", InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}},"required":["title"]}`)},
		{Name: "mcp__kerjan__list_tickets", Description: "List open tickets.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__kerjan__ping", Description: "Ping the kerjan server.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__dbx__dbx_list_tables", Description: "List database tables.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__dbx__ping", Description: "Ping the dbx server.", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
}

func callToolSearch(t *testing.T, tc core.ToolCtx, input string) core.ToolOutput {
	t.Helper()
	return callToolCtx(t, NewToolSearch(), tc, input)
}

func TestToolSearchSelectFullName(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"select:mcp__kerjan__create_ticket"}`)
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("status = %q", out.Status)
	}
	if !reflect.DeepEqual(out.Loaded, []string{"mcp__kerjan__create_ticket"}) {
		t.Fatalf("Loaded = %v", out.Loaded)
	}
	if !strings.Contains(out.Output, "## mcp__kerjan__create_ticket\nCreate a support ticket.") {
		t.Fatalf("output lacks the tool block:\n%s", out.Output)
	}
	if !strings.HasSuffix(out.Output, "\n\nLoaded: mcp__kerjan__create_ticket. Call them directly in your next step.") {
		t.Fatalf("output lacks the loaded line:\n%s", out.Output)
	}
	if strings.Contains(out.Output, "mcp__kerjan__ping") {
		t.Fatalf("select must return only the named tool:\n%s", out.Output)
	}
}

func TestToolSearchSelectBareUniqueName(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"select:create_ticket"}`)
	if !reflect.DeepEqual(out.Loaded, []string{"mcp__kerjan__create_ticket"}) {
		t.Fatalf("Loaded = %v\n%s", out.Loaded, out.Output)
	}
}

func TestToolSearchSelectUnknownName(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"select:mcp__kerjan__create_ticket,no_such_tool"}`)
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("status = %q", out.Status)
	}
	if !reflect.DeepEqual(out.Loaded, []string{"mcp__kerjan__create_ticket"}) {
		t.Fatalf("Loaded = %v", out.Loaded)
	}
	if !strings.Contains(out.Output, "Not found: no_such_tool") {
		t.Fatalf("unknown name is not reported as not found:\n%s", out.Output)
	}
}

func TestToolSearchSelectAmbiguousBareName(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"select:ping"}`)
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("status = %q", out.Status)
	}
	if len(out.Loaded) != 0 {
		t.Fatalf("ambiguous bare name loaded something: %v", out.Loaded)
	}
	if !strings.Contains(out.Output, "No deferred tool matched") || !strings.Contains(out.Output, "ping") {
		t.Fatalf("ambiguous bare name output = %q", out.Output)
	}
}

// Score per word: 3 tool part, 2 server, 1 description; ties keep name order;
// score 0 is excluded.
func TestToolSearchKeywordScores(t *testing.T) {
	specs := []core.ToolSpec{
		{Name: "mcp__aaa__ticket", Description: "A unique description with zzz.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__zzz__ticket", Description: "Plain.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__tickets__other", Description: "Plain.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__mmm__thing", Description: "Handles ticket data.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "mcp__mmm__nothing", Description: "Unrelated.", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	out := callToolSearch(t, core.ToolCtx{DeferredTools: specs}, `{"query":"ticket","limit":10}`)
	want := []string{"mcp__aaa__ticket", "mcp__zzz__ticket", "mcp__tickets__other", "mcp__mmm__thing"}
	if !reflect.DeepEqual(out.Loaded, want) {
		t.Fatalf("Loaded = %v, want %v\n%s", out.Loaded, want, out.Output)
	}
}

func TestToolSearchKeywordRankingTicketFirst(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"create ticket"}`)
	if len(out.Loaded) == 0 || out.Loaded[0] != "mcp__kerjan__create_ticket" {
		t.Fatalf("Loaded = %v, want create_ticket first", out.Loaded)
	}
}

func TestToolSearchBuiltinTools(t *testing.T) {
	specs := []core.ToolSpec{
		{Name: "calendar", Description: "Create and list calendar reminders and events.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "workflow", Description: "Manage scheduled automations and workflows.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "knowledge_write", Description: "Write pages into the knowledge vault.", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	out := callToolSearch(t, core.ToolCtx{DeferredTools: specs}, `{"query":"calendar reminder"}`)
	if len(out.Loaded) == 0 || out.Loaded[0] != "calendar" {
		t.Fatalf("Loaded = %v, want calendar first", out.Loaded)
	}
	sel := callToolSearch(t, core.ToolCtx{DeferredTools: specs}, `{"query":"select:workflow,knowledge_write"}`)
	if !reflect.DeepEqual(sel.Loaded, []string{"workflow", "knowledge_write"}) {
		t.Fatalf("select Loaded = %v", sel.Loaded)
	}
}

func TestToolSearchLimitDefaultAndCap(t *testing.T) {
	var specs []core.ToolSpec
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"} {
		specs = append(specs, core.ToolSpec{Name: "mcp__srv__" + name, Description: "gamma", InputSchema: json.RawMessage(`{"type":"object"}`)})
	}
	tc := core.ToolCtx{DeferredTools: specs}

	if out := callToolSearch(t, tc, `{"query":"gamma"}`); len(out.Loaded) != 5 {
		t.Fatalf("default limit Loaded = %d, want 5", len(out.Loaded))
	}
	if out := callToolSearch(t, tc, `{"query":"gamma","limit":3}`); len(out.Loaded) != 3 {
		t.Fatalf("limit 3 Loaded = %d, want 3", len(out.Loaded))
	}
	if out := callToolSearch(t, tc, `{"query":"gamma","limit":99}`); len(out.Loaded) != 10 {
		t.Fatalf("limit 99 Loaded = %d, want 10", len(out.Loaded))
	}
}

func TestToolSearchNoMatch(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{DeferredTools: searchSpecs()}, `{"query":"zzzznomatch"}`)
	if out.Status != core.ToolStatusSuccess {
		t.Fatalf("status = %q", out.Status)
	}
	if len(out.Loaded) != 0 {
		t.Fatalf("Loaded = %v, want empty", out.Loaded)
	}
	if !strings.Contains(out.Output, "No deferred tool matched") || !strings.Contains(out.Output, "select:") {
		t.Fatalf("no-match output = %q", out.Output)
	}
}

func TestToolSearchNoDeferredTools(t *testing.T) {
	out := callToolSearch(t, core.ToolCtx{}, `{"query":"anything"}`)
	if out.Status != core.ToolStatusError || out.Output != "no deferred tools" {
		t.Fatalf("output = %q status = %q", out.Output, out.Status)
	}
}

func TestToolSearchExactOutputFormat(t *testing.T) {
	spec := core.ToolSpec{
		Name:        "mcp__kerjan__create_ticket",
		Description: "Create a ticket.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`),
	}
	out := callToolSearch(t, core.ToolCtx{DeferredTools: []core.ToolSpec{spec}}, `{"query":"select:mcp__kerjan__create_ticket"}`)
	want := "## mcp__kerjan__create_ticket\n" +
		"Create a ticket.\n" +
		"Input schema: {\"type\":\"object\",\"properties\":{\"title\":{\"type\":\"string\"}}}\n" +
		"\n" +
		"Loaded: mcp__kerjan__create_ticket. Call them directly in your next step."
	if out.Output != want {
		t.Fatalf("output:\n%q\nwant:\n%q", out.Output, want)
	}
}

func fullBuiltinDeferredSpecs() []core.ToolSpec {
	guard := &Guard{}
	all := []core.Tool{
		NewCalendar(nil),
		NewWorkflow(nil),
		NewKnowledgeSearch(),
		NewKnowledgeRead(),
		NewKnowledgeWrite(),
		NewKnowledgeIngest(),
		NewMemoryRead(),
		NewMemoryWrite(),
		NewSessionSearch(),
		NewSkillWrite(),
		NewSecretRequest(),
		NewSendFile(guard),
		NewWebSearch(),
		NewWebFetch(guard),
		NewUsageStats(nil),
		NewMCPManage(),
		NewJobList(),
		NewJobOutput(),
		NewJobKill(),
	}
	specs := make([]core.ToolSpec, 0, len(all))
	for _, tool := range all {
		specs = append(specs, tool.Spec())
	}
	return specs
}

func TestToolSearchExactMultiToolNoIrrelevantNoise(t *testing.T) {
	specs := fullBuiltinDeferredSpecs()
	for _, input := range []string{
		`{"query":"calendar and workflow"}`,
		`{"query":"kalender dan workflow"}`,
		`{"query":"calendar, workflow"}`,
		`{"query":"select:calendar,workflow"}`,
		`{"queries":["calendar","workflow"]}`,
	} {
		out := callToolSearch(t, core.ToolCtx{DeferredTools: specs}, input)
		if out.Status != core.ToolStatusSuccess {
			t.Fatalf("%s: status=%q output=%q", input, out.Status, out.Output)
		}
		if want := []string{"calendar", "workflow"}; !reflect.DeepEqual(out.Loaded, want) {
			t.Fatalf("%s: Loaded = %v, want exact %v (0 irrelevant tools)", input, out.Loaded, want)
		}
	}
}

func TestToolSearchRelevanceCutoffDropsWeakMatches(t *testing.T) {
	specs := []core.ToolSpec{
		{Name: "calendar", Description: "Create calendar reminders and events.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "workflow", Description: "Create scheduled automations; can also trigger calendar jobs.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "memory_write", Description: "Remember facts like calendar preferences.", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "usage_stats", Description: "Show usage over a calendar date range.", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	// Default auto-discovery (no explicit limit) must not load description-only
	// weak matches when an exact/strong name match exists.
	out := callToolSearch(t, core.ToolCtx{DeferredTools: specs}, `{"query":"calendar reminder"}`)
	if want := []string{"calendar"}; !reflect.DeepEqual(out.Loaded, want) {
		t.Fatalf("Loaded = %v, want %v", out.Loaded, want)
	}
}

func TestToolSearchNativeModeAvoidsDuplicateSchemaAndReloads(t *testing.T) {
	specs := fullBuiltinDeferredSpecs()
	first := callToolSearch(t, core.ToolCtx{
		DeferredTools:     specs,
		NativeToolLoading: true,
	}, `{"query":"calendar and workflow"}`)
	if want := []string{"calendar", "workflow"}; !reflect.DeepEqual(first.Loaded, want) {
		t.Fatalf("first Loaded = %v, want %v", first.Loaded, want)
	}
	if strings.Contains(first.Output, "Input schema:") {
		t.Fatalf("native mode must not duplicate raw JSON schema in tool_result:\n%s", first.Output)
	}
	// Calling tool_search again for already-loaded tools returns a brief notice
	// and loads nothing new.
	second := callToolSearch(t, core.ToolCtx{
		DeferredTools:     specs,
		LoadedTools:       []string{"calendar", "workflow"},
		NativeToolLoading: true,
	}, `{"query":"select:calendar,workflow"}`)
	if len(second.Loaded) != 0 {
		t.Fatalf("second Loaded = %v, want empty", second.Loaded)
	}
	if !strings.Contains(second.Output, "Already loaded: calendar, workflow") {
		t.Fatalf("expected Already loaded message, got:\n%s", second.Output)
	}
}
