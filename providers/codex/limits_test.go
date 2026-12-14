package codex

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/router"
)

// REQ-CDX-007: FetchBalance maps wham/usage windows and plan_type with the
// same auth headers as a turn.
func TestFetchBalance(t *testing.T) {
	resetPrimary := time.Now().Add(time.Hour).Unix()
	resetSecondary := time.Now().Add(7 * 24 * time.Hour).Unix()
	var mu sync.Mutex
	var path string
	var header http.Header
	adapter, _, _ := newTestAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		path = r.URL.Path
		header = r.Header.Clone()
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plan_type": "plus",
			"rate_limit": map[string]any{
				"primary_window": map[string]any{
					"used_percent":         12.5,
					"limit_window_seconds": 18000,
					"reset_at":             resetPrimary,
				},
				"secondary_window": map[string]any{
					"used_percent":         3,
					"limit_window_seconds": 604800,
					"reset_at":             resetSecondary,
				},
			},
		})
	}, nil)

	update, err := adapter.FetchBalance(context.Background())
	if err != nil {
		t.Fatalf("FetchBalance: %v", err)
	}
	if !update.MergeWindows || update.Kind != Kind || update.Plan == nil || update.Plan.Name != "plus" {
		t.Fatalf("update = %+v", update)
	}
	if update.Error == nil || *update.Error != "" {
		t.Fatalf("error = %v, want cleared", update.Error)
	}
	if len(update.Windows) != 2 {
		t.Fatalf("windows = %+v", update.Windows)
	}
	primary, secondary := update.Windows[0], update.Windows[1]
	if primary.Type != windowPrimary || primary.Label != "5h" || primary.Source != router.WindowSourceUsageProbe ||
		primary.Utilization == nil || *primary.Utilization != 0.125 {
		t.Fatalf("primary = %+v", primary)
	}
	if secondary.Type != windowSecondary || secondary.Label != "weekly" || secondary.Utilization == nil || *secondary.Utilization != 0.03 {
		t.Fatalf("secondary = %+v", secondary)
	}
	if primary.ResetsAt == nil || primary.ResetsAt.Unix() != resetPrimary ||
		secondary.ResetsAt == nil || secondary.ResetsAt.Unix() != resetSecondary {
		t.Fatalf("resets = %v / %v", primary.ResetsAt, secondary.ResetsAt)
	}

	mu.Lock()
	defer mu.Unlock()
	if path != "/wham/usage" {
		t.Fatalf("path = %q", path)
	}
	if header.Get("Authorization") == "" || header.Get("chatgpt-account-id") != "acct-test" ||
		header.Get("originator") != "lana" || header.Get("User-Agent") != userAgent ||
		header.Get("Accept") != "application/json" {
		t.Fatalf("headers = %v", header)
	}
}

// REQ-CDX-007: the window label names 300 minutes "5h", 10080 "weekly", and
// anything else "<n>m".
func TestWindowLabel(t *testing.T) {
	cases := map[int]string{300: "5h", 10080: "weekly", 60: "60m", 0: ""}
	for minutes, want := range cases {
		if got := windowLabel(minutes); got != want {
			t.Fatalf("windowLabel(%d) = %q, want %q", minutes, got, want)
		}
	}
}
