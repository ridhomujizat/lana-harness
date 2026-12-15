package web

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/usage"
)

// fakeUsageBackend adds the usage port to the in-memory backend.
type fakeUsageBackend struct {
	*fakeWebBackend
	payload   usage.Payload
	err       error
	gotRange  string
	gotFrom   string
	gotTo     string
	gotEnv    string
	gotSource string
	called    bool
}

func (b *fakeUsageBackend) Usage(_ context.Context, q usage.Query) (usage.Payload, error) {
	b.called = true
	b.gotRange, b.gotFrom, b.gotTo, b.gotEnv, b.gotSource = q.Range, q.From, q.To, q.Env, q.Source
	return b.payload, b.err
}

func sampleUsage() usage.Payload {
	return usage.Payload{
		Range:        "30d",
		Env:          "all",
		Source:       "all",
		From:         1,
		To:           2,
		BucketMS:     86_400_000,
		Scan:         usage.Progress{Running: true, FilesDone: 1, FilesTotal: 3},
		Now:          usage.NowStats{SessionsRunning: 2, SessionsWaitingInput: 1},
		Totals:       usage.Totals{CostUSD: 1.5, Tokens: 42, Sessions: 3},
		CostByType:   usage.CostByType{Input: 1},
		Sources:      []usage.SourceStat{{Source: "claude", Tokens: 42}},
		Environments: []usage.EnvStat{{Env: "workbench", Tokens: 42}},
		Series:       []usage.SeriesPoint{{Start: 1}},
		ByModel:      []usage.ModelStat{{Model: "claude-opus-5"}},
		ByProject:    []usage.ProjectStat{{Project: "lana-harness"}},
		ByDay:        []usage.DayStat{{Start: 1}},
	}
}

// TestUsageShapeCoversAPIUSG001 covers the API-USG-001 shape and that the
// query params reach the backend.
func TestUsageShapeCoversAPIUSG001(t *testing.T) {
	backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage?range=7d&env=workbench&source=claude", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if backend.gotRange != "7d" || backend.gotEnv != "workbench" || backend.gotSource != "claude" {
		t.Fatalf("backend params = %q/%q/%q, want 7d/workbench/claude", backend.gotRange, backend.gotEnv, backend.gotSource)
	}
	var got usage.Payload
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", rr.Body.String(), err)
	}
	if !reflect.DeepEqual(got, sampleUsage()) {
		t.Fatalf("payload = %+v, want %+v", got, sampleUsage())
	}
}

// TestUsageDefaults covers the 30d/all/all defaults when the query is empty.
func TestUsageDefaults(t *testing.T) {
	backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
	s, cookie, _ := newLoggedInSessionServer(t, backend)

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if backend.gotRange != defaultUsageRange || backend.gotEnv != defaultUsageEnv || backend.gotSource != defaultUsageSource {
		t.Fatalf("backend params = %q/%q/%q, want %q/%q/%q",
			backend.gotRange, backend.gotEnv, backend.gotSource, defaultUsageRange, defaultUsageEnv, defaultUsageSource)
	}
}

// TestUsageBadParamsIs400 covers API-USG-001: an invalid range, env or source
// is invalid_request and never reaches the backend.
func TestUsageBadParamsIs400(t *testing.T) {
	cases := []string{
		"range=1h",
		"range=week",
		"range=custom",
		"range=custom&from=2026-12-01",
		"range=custom&from=2026-12-01&to=12/09/2026",
		"range=custom&from=2026-12-09&to=2026-12-01",
		"range=custom&from=2025-01-01&to=2026-12-01",
		"env=desktop",
		"env=LANA",
		"source=gpt",
		"source=Claude",
		"source=CMD",
		"source=codewhale",
	}
	for _, query := range cases {
		backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage?"+query, "", cookie, ""))
		assertAuthError(t, rr, http.StatusBadRequest, "invalid_request")
		if backend.called {
			t.Fatalf("%s reached the backend", query)
		}
	}
}

// TestUsageAcceptableParams covers each allowed value reaching the backend.
func TestUsageAcceptableParams(t *testing.T) {
	for _, query := range []string{
		"range=24h", "range=7d", "range=30d", "range=90d",
		"range=custom&from=2026-12-01&to=2026-12-09", "range=custom&from=2026-12-09&to=2026-12-09",
		"range=7d&from=bad&to=bad",
		"env=all", "env=workbench", "env=lana", "env=terminal",
		"source=all", "source=claude", "source=lana", "source=omp", "source=agy",
		"source=cmd", "source=dsh", "source=proxy", "source=codex",
	} {
		backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
		s, cookie, _ := newLoggedInSessionServer(t, backend)
		rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage?"+query, "", cookie, ""))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %q", query, rr.Code, rr.Body.String())
		}
	}
}

// TestUsageCustomRangeReachesBackend covers REQ-USG-017: a custom range passes
// its days to the backend, and a preset drops them.
func TestUsageCustomRangeReachesBackend(t *testing.T) {
	backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
	s, cookie, _ := newLoggedInSessionServer(t, backend)
	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage?range=custom&from=2026-12-01&to=2026-12-09", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if backend.gotRange != "custom" || backend.gotFrom != "2026-12-01" || backend.gotTo != "2026-12-09" {
		t.Fatalf("backend got %q %q %q", backend.gotRange, backend.gotFrom, backend.gotTo)
	}

	backend = &fakeUsageBackend{fakeWebBackend: newFakeWebBackend(), payload: sampleUsage()}
	s, cookie, _ = newLoggedInSessionServer(t, backend)
	rr = serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage?range=7d&from=2026-12-01&to=2026-12-09", "", cookie, ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if backend.gotFrom != "" || backend.gotTo != "" {
		t.Fatalf("a preset passed days %q %q", backend.gotFrom, backend.gotTo)
	}
}

// TestUsageWithoutPortIs500 covers a Backend that does not implement the
// optional UsageBackend port.
func TestUsageWithoutPortIs500(t *testing.T) {
	s, cookie, _ := newLoggedInSessionServer(t, newFakeWebBackend())

	rr := serveAuth(s, sessionTestRequest(http.MethodGet, "/v1/usage", "", cookie, ""))
	assertAuthError(t, rr, http.StatusInternalServerError, "internal_error")
}

// TestUsageRequiresAuth covers the auth middleware on the route.
func TestUsageRequiresAuth(t *testing.T) {
	backend := &fakeUsageBackend{fakeWebBackend: newFakeWebBackend()}
	s, _ := newSessionTestServer(t, backend)

	rr := serveAuth(s, authRequest(http.MethodGet, "/v1/usage", ""))
	assertAuthError(t, rr, http.StatusUnauthorized, "unauthenticated")
}
