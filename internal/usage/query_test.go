package usage

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func seededStore(t *testing.T, rows []Row) *Store {
	t.Helper()
	store := openTestStore(t, t.TempDir())
	store.mu.Lock()
	store.files["fixture"] = &fileState{Path: "fixture", Kind: kindClaude, Rows: aggregateRows(nil, rows)}
	store.mu.Unlock()
	return store
}

func dashboardFixtures() ([]Row, EnvFunc) {
	at := func(month time.Month, day, hour int) int64 {
		return time.Date(2026, month, day, hour, 0, 0, 0, time.UTC).UnixMilli()
	}
	rows := []Row{
		{
			Hour:   time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli(),
			Source: SourceClaude, Session: "cold", Project: "proj-old", Model: "claude-opus-4-6",
			Calls: 1, Input: 1, Output: 1, CostUSD: 100,
		},
		{
			Hour: at(time.January, 10, 9), Source: SourceClaude, Session: "c1", Project: "proj-a", Model: "claude-opus-4-6",
			Calls: 1, Input: 1_000_000, CacheRead: 2_000_000, Output: 1_000_000, CostUSD: 31,
		},
		{
			Hour: at(time.January, 11, 10), Source: SourceClaude, Session: "c2", Project: "proj-b", Model: "claude-opus-5-5",
			Fast: true, Calls: 1, Input: 1_000_000, CostUSD: 8,
		},
		{
			Hour: at(time.January, 12, 11), Source: SourceOMP, Session: "o1", Project: "proj-a", Model: "anthropic/claude-opus-5-5",
			Calls: 1, Input: 100, Output: 50, CostUSD: 2.5,
		},
		{
			Hour: at(time.January, 13, 12), Source: SourceAgy, Session: "a1", Project: "", Model: "gemini-3.8-flash-n",
			Calls: 1, Input: 1000, CacheRead: 500, Reasoning: 10, Output: 20, Unpriced: 1530,
		},
		{
			Hour: at(time.January, 14, 13), Source: SourceLana, Session: "l1", Project: "assistant", Model: "some-router-model",
			Calls: 1, Input: 10, Output: 5, CostUSD: 0.75,
		},
	}
	env := func(row Row) string {
		switch row.Source {
		case SourceLana:
			return EnvLana
		case SourceAgy:
			return EnvWorkbench
		}
		if row.Session == "c1" {
			return EnvWorkbench
		}
		return EnvTerminal
	}
	return rows, env
}

func TestDashboardAggregatesAndFilters(t *testing.T) {
	rows, env := dashboardFixtures()
	store := seededStore(t, rows)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	query := Query{Range: "30d", Now: now, Loc: time.UTC}
	payload := store.Dashboard(query, env)

	if payload.Range != "30d" || payload.Env != "all" || payload.Source != "all" {
		t.Fatalf("echo = %+v", payload)
	}
	if payload.From != time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli() ||
		payload.To != time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC).UnixMilli() ||
		payload.BucketMS != dayMS {
		t.Fatalf("window = %+v", payload)
	}
	if payload.Scan != (Progress{}) || payload.Now != (NowStats{}) {
		t.Fatalf("scan/now must stay zero: %+v %+v", payload.Scan, payload.Now)
	}

	totals := payload.Totals
	if !almostEqual(totals.CostUSD, 42.25) {
		t.Fatalf("cost = %v, want 42.25", totals.CostUSD)
	}
	if !totals.CostPartial || totals.UnpricedTokens != 1530 {
		t.Fatalf("partial = %+v", totals)
	}
	if totals.Sessions != 5 {
		t.Fatalf("sessions = %d, want 5", totals.Sessions)
	}
	if totals.Tokens != 5_001_695 || totals.InputTokens != 2_001_110 ||
		totals.CacheReadTokens != 2_000_500 || totals.CacheWriteTokens != 0 ||
		totals.OutputTokens != 1_000_075 || totals.ReasoningTokens != 10 {
		t.Fatalf("totals = %+v", totals)
	}
	if !almostEqual(totals.CacheSavingsUSD, 9) {
		t.Fatalf("cache savings = %v, want 9", totals.CacheSavingsUSD)
	}
	if !almostEqual(totals.FastCostUSD, 8) {
		t.Fatalf("fast cost = %v, want 8", totals.FastCostUSD)
	}

	if !almostEqual(payload.CostByType.Input, 13) ||
		!almostEqual(payload.CostByType.CacheRead, 1) ||
		!almostEqual(payload.CostByType.CacheWrite, 0) ||
		!almostEqual(payload.CostByType.Output, 25) ||
		!almostEqual(payload.CostByType.Other, 3.25) {
		t.Fatalf("cost_by_type = %+v", payload.CostByType)
	}

	if len(payload.Sources) != 4 {
		t.Fatalf("sources = %+v, want 4 rows", payload.Sources)
	}
	wantSource := []string{SourceClaude, SourceOMP, SourceLana, SourceAgy}
	for i, source := range wantSource {
		if payload.Sources[i].Source != source {
			t.Fatalf("sources[%d] = %+v, want %q", i, payload.Sources[i], source)
		}
	}
	claude := payload.Sources[0]
	if claude.Sessions != 2 || !almostEqual(claude.CostUSD, 39) || claude.Tokens != 5_000_000 ||
		claude.CachedTokens != 2_000_000 ||
		claude.FirstAt != time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("claude source = %+v", claude)
	}
	if agy := payload.Sources[3]; agy.CachedTokens != 500 || agy.Sessions != 1 {
		t.Fatalf("agy source = %+v", agy)
	}

	if len(payload.Environments) != 3 {
		t.Fatalf("environments = %+v", payload.Environments)
	}
	wantEnv := []string{EnvWorkbench, EnvTerminal, EnvLana}
	for i, name := range wantEnv {
		if payload.Environments[i].Env != name {
			t.Fatalf("environments[%d] = %+v, want %q", i, payload.Environments[i], name)
		}
	}
	if workbench := payload.Environments[0]; !almostEqual(workbench.CostUSD, 31) ||
		workbench.Tokens != 4_001_530 || workbench.Sessions != 2 {
		t.Fatalf("workbench = %+v", workbench)
	}

	if len(payload.Series) != 31 {
		t.Fatalf("series = %d buckets, want 31", len(payload.Series))
	}
	if payload.Series[0].Sources == nil || len(payload.Series[0].Sources) != 0 {
		t.Fatalf("empty bucket = %+v", payload.Series[0])
	}
	jan10 := payload.Series[8]
	if jan10.Start != time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("series[8].start = %d", jan10.Start)
	}
	if value := jan10.Sources[SourceClaude]; !almostEqual(value.CostUSD, 31) || value.Tokens != 4_000_000 {
		t.Fatalf("series[8] claude = %+v", jan10.Sources)
	}

	if len(payload.ByDay) != 31 {
		t.Fatalf("by_day = %d, want 31", len(payload.ByDay))
	}
	if payload.ByDay[0].Start != time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("by_day[0] = %+v, want newest first", payload.ByDay[0])
	}
	if payload.ByDay[30].Start != time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("by_day[30] = %+v", payload.ByDay[30])
	}
	var jan10Day DayStat
	for _, day := range payload.ByDay {
		if day.Start == time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC).UnixMilli() {
			jan10Day = day
		}
	}
	if !almostEqual(jan10Day.CostUSD, 31) || jan10Day.Tokens != 4_000_000 || jan10Day.Sessions != 1 {
		t.Fatalf("jan 10 day = %+v", jan10Day)
	}

	if len(payload.ByModel) != 5 {
		t.Fatalf("by_model = %+v", payload.ByModel)
	}
	if first := payload.ByModel[0]; first.Model != "claude-opus-4-6" || first.Source != SourceClaude ||
		!almostEqual(first.CostUSD, 31) || first.Sessions != 1 {
		t.Fatalf("by_model[0] = %+v", first)
	}
	if len(payload.ByProject) != 5 {
		t.Fatalf("by_project = %+v", payload.ByProject)
	}
	if first := payload.ByProject[0]; first.Project != "proj-a" || first.Source != SourceClaude {
		t.Fatalf("by_project[0] = %+v", first)
	}

	// Source filter.
	omp := store.Dashboard(Query{Range: "30d", Source: SourceOMP, Now: now, Loc: time.UTC}, env)
	if omp.Source != SourceOMP || len(omp.Sources) != 1 || omp.Sources[0].Source != SourceOMP {
		t.Fatalf("omp sources = %+v", omp.Sources)
	}
	if !almostEqual(omp.Totals.CostUSD, 2.5) || omp.Totals.Sessions != 1 || omp.Totals.Tokens != 150 {
		t.Fatalf("omp totals = %+v", omp.Totals)
	}
	if len(omp.Environments) != 1 || omp.Environments[0].Env != EnvTerminal {
		t.Fatalf("omp environments = %+v", omp.Environments)
	}

	// Environment filter.
	workbench := store.Dashboard(Query{Range: "30d", Env: EnvWorkbench, Now: now, Loc: time.UTC}, env)
	if workbench.Env != EnvWorkbench || !almostEqual(workbench.Totals.CostUSD, 31) ||
		workbench.Totals.Sessions != 2 || workbench.Totals.Tokens != 4_001_530 {
		t.Fatalf("workbench totals = %+v", workbench.Totals)
	}
	if len(workbench.Sources) != 2 {
		t.Fatalf("workbench sources = %+v", workbench.Sources)
	}
	lana := store.Dashboard(Query{Range: "30d", Env: EnvLana, Now: now, Loc: time.UTC}, env)
	if !almostEqual(lana.Totals.CostUSD, 0.75) || len(lana.Sources) != 1 || lana.Sources[0].Source != SourceLana {
		t.Fatalf("lana = %+v", lana)
	}
}

func TestDashboardJSONListsAreNeverNull(t *testing.T) {
	rows, env := dashboardFixtures()
	payload := seededStore(t, rows).Dashboard(Query{
		Range: "30d", Now: time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC), Loc: time.UTC,
	}, env)
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), "null") {
		t.Fatalf("payload contains null: %s", data)
	}
}

func TestDashboardNilEnvIsTerminal(t *testing.T) {
	rows := []Row{{
		Hour:   time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC).UnixMilli(),
		Source: SourceClaude, Session: "s", Model: "claude-opus-4-6", Calls: 1, Input: 1, CostUSD: 1,
	}}
	store := seededStore(t, rows)
	payload := store.Dashboard(Query{Range: "30d", Now: time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC), Loc: time.UTC}, nil)
	if len(payload.Environments) != 1 || payload.Environments[0].Env != EnvTerminal {
		t.Fatalf("environments = %+v", payload.Environments)
	}
	terminal := store.Dashboard(Query{Range: "30d", Env: EnvTerminal, Now: time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC), Loc: time.UTC}, nil)
	if terminal.Totals.Sessions != 1 {
		t.Fatalf("terminal filter with nil env = %+v", terminal.Totals)
	}
}

func TestDashboardRangesAndBuckets(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	utc := time.UTC
	tests := []struct {
		name     string
		buckets  int
		from     int64
		to       int64
		bucketMS int64
	}{
		{"24h", 25, time.Date(2026, 1, 31, 12, 0, 0, 0, utc).UnixMilli(), time.Date(2026, 2, 1, 13, 0, 0, 0, utc).UnixMilli(), hourMS},
		{"7d", 8, time.Date(2026, 1, 25, 0, 0, 0, 0, utc).UnixMilli(), time.Date(2026, 2, 2, 0, 0, 0, 0, utc).UnixMilli(), dayMS},
		{"30d", 31, time.Date(2026, 1, 2, 0, 0, 0, 0, utc).UnixMilli(), time.Date(2026, 2, 2, 0, 0, 0, 0, utc).UnixMilli(), dayMS},
		{"90d", 91, time.Date(2025, 11, 3, 0, 0, 0, 0, utc).UnixMilli(), time.Date(2026, 2, 2, 0, 0, 0, 0, utc).UnixMilli(), dayMS},
	}
	for _, tt := range tests {
		payload := store.Dashboard(Query{Range: tt.name, Now: now, Loc: utc}, nil)
		if payload.Range != tt.name || len(payload.Series) != tt.buckets ||
			payload.From != tt.from || payload.To != tt.to || payload.BucketMS != tt.bucketMS {
			t.Fatalf("%s = range %q buckets %d from %d to %d bucket %d", tt.name,
				payload.Range, len(payload.Series), payload.From, payload.To, payload.BucketMS)
		}
	}

	// An invalid or empty range falls back to 30d; empty filters mean all.
	fallback := store.Dashboard(Query{Range: "1h", Now: now, Loc: utc}, nil)
	if fallback.Range != "30d" || fallback.Env != "all" || fallback.Source != "all" {
		t.Fatalf("fallback = %+v", fallback)
	}
	empty := store.Dashboard(Query{Now: now, Loc: utc}, nil)
	if empty.Range != "30d" {
		t.Fatalf("empty range = %q", empty.Range)
	}

	// Daily buckets use the local calendar midnight, not UTC midnight.
	loc := time.FixedZone("UTC+7", 7*60*60)
	local := store.Dashboard(Query{Range: "7d", Now: now, Loc: loc}, nil)
	wantFrom := time.Date(2026, 1, 25, 0, 0, 0, 0, loc).UnixMilli()
	wantTo := time.Date(2026, 2, 2, 0, 0, 0, 0, loc).UnixMilli()
	if local.From != wantFrom || local.To != wantTo {
		t.Fatalf("local window = %d..%d, want %d..%d", local.From, local.To, wantFrom, wantTo)
	}
}
