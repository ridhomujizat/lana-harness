package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// Usage window types (REQ-CDX-007). The UI names the primary and secondary
// windows; the label carries the duration ("5h", "weekly", "<n>m").
const (
	windowPrimary   = "primary"
	windowSecondary = "secondary"
)

// reportLimits pushes the window values of a response's headers to the
// router (REQ-CDX-007). A response without a window header pushes nothing.
func (a *Adapter) reportLimits(header http.Header) {
	if a.limits == nil {
		return
	}
	windows := parseLimitHeaders(header, a.now())
	if len(windows) == 0 {
		return
	}
	a.limits(router.LimitUpdate{
		Provider:     a.Name,
		Kind:         Kind,
		At:           a.now().UTC(),
		MergeWindows: true,
		Windows:      windows,
	})
}

// parseLimitHeaders reads x-codex-{primary,secondary}-{used-percent,
// window-minutes, reset-at} (wire facts).
func parseLimitHeaders(header http.Header, now time.Time) []router.Window {
	out := make([]router.Window, 0, 2)
	for _, item := range []struct {
		typ    string
		prefix string
	}{
		{windowPrimary, "x-codex-primary"},
		{windowSecondary, "x-codex-secondary"},
	} {
		if window, ok := parseLimitWindow(header, item.prefix, item.typ, now); ok {
			out = append(out, window)
		}
	}
	return out
}

func parseLimitWindow(header http.Header, prefix, typ string, now time.Time) (router.Window, bool) {
	usedRaw := strings.TrimSpace(header.Get(prefix + "-used-percent"))
	minutesRaw := strings.TrimSpace(header.Get(prefix + "-window-minutes"))
	resetRaw := strings.TrimSpace(header.Get(prefix + "-reset-at"))
	if usedRaw == "" && minutesRaw == "" && resetRaw == "" {
		return router.Window{}, false
	}
	window := router.Window{Type: typ, Source: router.WindowSourceStream}
	if used, err := strconv.ParseFloat(usedRaw, 64); err == nil {
		utilization := used / 100
		window.Utilization = &utilization
	}
	if minutes, err := strconv.Atoi(minutesRaw); err == nil {
		window.Label = windowLabel(minutes)
	}
	if reset, err := strconv.ParseFloat(resetRaw, 64); err == nil {
		if wait := untilUnix(reset, now); wait > 0 {
			at := now.Add(wait).UTC()
			window.ResetsAt = &at
		}
	}
	return window, true
}

// windowLabel names a window by its length: 300 minutes is "5h", 10080
// minutes is "weekly", anything else "<n>m" (REQ-CDX-007).
func windowLabel(minutes int) string {
	switch {
	case minutes <= 0:
		return ""
	case minutes == 300:
		return "5h"
	case minutes == 10080:
		return "weekly"
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

// usageResponse is the GET /wham/usage answer (wire facts).
type usageResponse struct {
	PlanType  string `json:"plan_type"`
	RateLimit struct {
		PrimaryWindow   *usageWindow `json:"primary_window"`
		SecondaryWindow *usageWindow `json:"secondary_window"`
	} `json:"rate_limit"`
}

type usageWindow struct {
	UsedPercent        *float64 `json:"used_percent"`
	LimitWindowSeconds int      `json:"limit_window_seconds"`
	ResetAt            float64  `json:"reset_at"`
}

// FetchBalance refreshes an account's windows and plan through
// GET {base}/wham/usage (REQ-CDX-007). It is the router's Refresh button for
// an account that has made no call yet.
func (a *Adapter) FetchBalance(ctx context.Context) (router.LimitUpdate, error) {
	resp, secrets, err := a.doAuth(ctx, http.MethodGet, a.base+"/wham/usage", nil, false)
	if err != nil {
		return router.LimitUpdate{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return router.LimitUpdate{}, a.responseError(resp, secrets...)
	}
	var payload usageResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxErrorBody)).Decode(&payload); err != nil {
		return router.LimitUpdate{}, &core.ProviderError{Class: "server", Message: "invalid usage response"}
	}
	now := a.now()
	update := router.LimitUpdate{
		Provider:     a.Name,
		Kind:         Kind,
		At:           now.UTC(),
		MergeWindows: true,
	}
	if window := usageWindowLimit(windowPrimary, payload.RateLimit.PrimaryWindow, now); window != nil {
		update.Windows = append(update.Windows, *window)
	}
	if window := usageWindowLimit(windowSecondary, payload.RateLimit.SecondaryWindow, now); window != nil {
		update.Windows = append(update.Windows, *window)
	}
	if payload.PlanType != "" {
		update.Plan = &router.Plan{Name: payload.PlanType}
	}
	noError := ""
	update.Error = &noError
	return update, nil
}

// usageWindowLimit converts a wham window to a router window.
func usageWindowLimit(typ string, window *usageWindow, now time.Time) *router.Window {
	if window == nil {
		return nil
	}
	out := router.Window{Type: typ, Source: router.WindowSourceUsageProbe}
	if window.UsedPercent != nil {
		utilization := *window.UsedPercent / 100
		out.Utilization = &utilization
	}
	out.Label = windowLabel(window.LimitWindowSeconds / 60)
	if wait := untilUnix(window.ResetAt, now); wait > 0 {
		at := now.Add(wait).UTC()
		out.ResetsAt = &at
	}
	return &out
}
