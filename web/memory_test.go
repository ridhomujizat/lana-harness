package web

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
)

func TestMemoryOverviewAndAboutYouMarkdownRoundTrip(t *testing.T) {
	home := t.TempDir()
	store := &testSettingsStore{home: home, agents: []string{"coder", "postman"}}
	s, cookie, csrf := newSettingsTestServer(t, store)

	// Seed legacy USER.md and coder MEMORY.md.
	legacyUser := "My name is Ridho.\n§\nPrefer Indonesian.\n"
	if err := os.WriteFile(agenthome.SharedUser(home), []byte(legacyUser), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agenthome.WriteFile(agenthome.Paths(home, "coder").Memory, agenthome.Join([]string{"Use pnpm.", "Use Nix."})); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated request is rejected.
	unauth := serveAuth(s, settingsRequest(http.MethodGet, "/v1/memory", "", nil, ""))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /v1/memory = %d, want 401", unauth.Code)
	}

	// GET /v1/memory hides § delimiters in editor display without rewriting disk.
	rr := serveAuth(s, settingsRequest(http.MethodGet, "/v1/memory", "", cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/memory = %d, body = %s", rr.Code, rr.Body.String())
	}
	var overview memoryOverviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(overview.AboutYou.Content, agenthome.Separator) {
		t.Fatalf("overview exposed §: %q", overview.AboutYou.Content)
	}
	if !overview.AboutYou.LegacyDelimiters || overview.AboutYou.Limit != agenthome.UserLimit {
		t.Fatalf("about_you = %+v", overview.AboutYou)
	}
	if len(overview.Agents) != 2 || overview.Agents[0].Name != "coder" || overview.Agents[0].MemoryCount != 2 || overview.Agents[1].MemoryCount != 0 {
		t.Fatalf("agents = %+v", overview.Agents)
	}
	diskAfterGet, _ := os.ReadFile(agenthome.SharedUser(home))
	if string(diskAfterGet) != legacyUser {
		t.Fatalf("GET /v1/memory rewrote USER.md on disk")
	}

	// PUT /v1/memory/about saves manual natural Markdown (including arbitrary
	// headings, lists, and preferences not limited by auto-capture rules).
	manualMD := "# About me\n\nMy name is Ridho.\n\n## Communication\n\n- Prefer Indonesian with English technical terms.\n- Timezone: Asia/Jakarta.\n"
	body, _ := json.Marshal(map[string]any{
		"content":          manualMD,
		"expected_version": overview.AboutYou.Version,
	})
	rr = serveAuth(s, settingsRequest(http.MethodPut, "/v1/memory/about", string(body), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /v1/memory/about = %d, body = %s", rr.Code, rr.Body.String())
	}
	diskAfterPut, _ := os.ReadFile(agenthome.SharedUser(home))
	if string(diskAfterPut) != manualMD {
		t.Fatalf("saved Markdown did not round-trip verbatim:\ngot:  %q\nwant: %q", string(diskAfterPut), manualMD)
	}

	// Stale version fails with 409 stale_version.
	rr = serveAuth(s, settingsRequest(http.MethodPut, "/v1/memory/about", string(body), cookie, csrf))
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale PUT /v1/memory/about = %d, want 409", rr.Code)
	}

	// Over-limit fails with 422 over_limit.
	overBody, _ := json.Marshal(map[string]any{
		"content":          strings.Repeat("x", agenthome.UserLimit+1),
		"expected_version": fileVersion(diskAfterPut),
	})
	rr = serveAuth(s, settingsRequest(http.MethodPut, "/v1/memory/about", string(overBody), cookie, csrf))
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("over-limit PUT /v1/memory/about = %d, want 422", rr.Code)
	}
}

func TestMemoryAgentCRUDPromoteAndReviewCleanupAPI(t *testing.T) {
	home := t.TempDir()
	store := &testSettingsStore{home: home, agents: []string{"coder", "postman"}}
	s, cookie, csrf := newSettingsTestServer(t, store)

	// Unknown agent is rejected independently by backend.
	rr := serveAuth(s, settingsRequest(http.MethodGet, "/v1/memory/agents/nonexistent", "", cookie, csrf))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown agent GET = %d, want 404", rr.Code)
	}

	// Read empty coder memory and save two entries.
	rr = serveAuth(s, settingsRequest(http.MethodGet, "/v1/memory/agents/coder", "", cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET coder memory = %d", rr.Code)
	}
	var detail agentMemoryDetailResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	putBody, _ := json.Marshal(map[string]any{
		"entries":          []string{"Timezone: Asia/Jakarta.", "Use pnpm for JS projects."},
		"expected_version": detail.Version,
	})
	rr = serveAuth(s, settingsRequest(http.MethodPut, "/v1/memory/agents/coder", string(putBody), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT coder memory = %d, body = %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}

	// Explicitly promote entry 1 from coder to About you.
	promoteBody, _ := json.Marshal(map[string]any{
		"agent":                  "coder",
		"entry_id":               1,
		"expected_agent_version": detail.Version,
		"expected_about_version": fileVersion(nil),
		"remove_from_agent":      true,
	})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/promote", string(promoteBody), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /v1/memory/promote = %d, body = %s", rr.Code, rr.Body.String())
	}
	var promoted promoteMemoryResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &promoted); err != nil {
		t.Fatal(err)
	}
	if len(promoted.AgentEntries) != 1 || promoted.AgentEntries[0].Content != "Use pnpm for JS projects." {
		t.Fatalf("promoted agent_entries = %+v", promoted.AgentEntries)
	}
	if !strings.Contains(promoted.AboutContent, "Timezone: Asia/Jakarta.") {
		t.Fatalf("promoted about_content = %q", promoted.AboutContent)
	}

	// Add an operational rule to USER.md, review it, preview cleanup, apply with confirm, and restore.
	dirtyUser := "# About me\n\nMy name is Ridho.\n\n- Always delegate coding tasks to Claude Code CLI.\n- Temporary: buy coffee beans tomorrow.\n"
	if err := os.WriteFile(agenthome.SharedUser(home), []byte(dirtyUser), 0o600); err != nil {
		t.Fatal(err)
	}

	rr = serveAuth(s, settingsRequest(http.MethodGet, "/v1/memory/review", "", cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/memory/review = %d, body = %s", rr.Code, rr.Body.String())
	}
	var review reviewMemoryResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	if len(review.Items) != 3 {
		t.Fatalf("review items = %+v, want 3", review.Items)
	}

	decisions := []agenthome.ReviewDecision{
		{ID: "u1", Action: agenthome.ActionKeep},
		{ID: "u2", Action: agenthome.ActionMove, TargetAgent: "coder"},
		{ID: "u3", Action: agenthome.ActionRemove},
	}
	previewBody, _ := json.Marshal(map[string]any{"decisions": decisions})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/review/preview", string(previewBody), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /v1/memory/review/preview = %d, body = %s", rr.Code, rr.Body.String())
	}

	// Missing confirm must be rejected with 400.
	unconfirmedBody, _ := json.Marshal(map[string]any{
		"expected_version": review.Version,
		"confirm":          false,
		"decisions":        decisions,
	})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/review/apply", string(unconfirmedBody), cookie, csrf))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed apply = %d, want 400", rr.Code)
	}

	// Confirmed apply succeeds and returns a recoverable backup name.
	confirmedBody, _ := json.Marshal(map[string]any{
		"expected_version": review.Version,
		"confirm":          true,
		"decisions":        decisions,
	})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/review/apply", string(confirmedBody), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("confirmed apply = %d, body = %s", rr.Code, rr.Body.String())
	}
	var applied agenthome.CleanupResult
	if err := json.Unmarshal(rr.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.BackupName == "" || applied.Moved != 1 || applied.Removed != 1 {
		t.Fatalf("applied = %+v", applied)
	}

	// Path traversal on restore is rejected.
	badRestore, _ := json.Marshal(map[string]any{"backup": "../USER.md", "expected_version": applied.Version})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/review/restore", string(badRestore), cookie, csrf))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("traversal restore = %d, want 400", rr.Code)
	}

	// Valid restore recovers the exact pre-cleanup USER.md.
	goodRestore, _ := json.Marshal(map[string]any{"backup": applied.BackupName, "expected_version": applied.Version})
	rr = serveAuth(s, settingsRequest(http.MethodPost, "/v1/memory/review/restore", string(goodRestore), cookie, csrf))
	if rr.Code != http.StatusOK {
		t.Fatalf("restore = %d, body = %s", rr.Code, rr.Body.String())
	}
	restored, _ := os.ReadFile(agenthome.SharedUser(home))
	if string(restored) != dirtyUser {
		t.Fatalf("restored USER.md mismatch")
	}
}
