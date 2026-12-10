package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/routerdb"
	"github.com/ridhomujizat/lana-harness/internal/usage"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/providers/commandcode"
	"github.com/ridhomujizat/lana-harness/web"
)

// The usage dashboard port of spec 86: webBackend folds the local coding-agent
// histories (REQ-USG-001..004) into one index and serves it through API-USG-001.

var _ web.UsageBackend = (*webBackend)(nil)

const (
	// usageScanFresh is how long a finished scan keeps the endpoint from
	// starting another (REQ-USG-008).
	usageScanFresh = 60 * time.Second
	// usageRuntimeFresh is how long the Lana runtime session id cache is used
	// before it is refreshed (REQ-USG-005).
	usageRuntimeFresh = 60 * time.Second
)

// usageIndex returns the lazily opened usage index. A backend without a Lana
// home has none.
func (b *webBackend) usageIndex() *usage.Store {
	if b.home == "" {
		return nil
	}
	b.usageOnce.Do(func() {
		path := filepath.Join(b.home, "usage", "index.json")
		store, err := usage.Open(path)
		if err != nil {
			slog.Warn("web: open usage index", "path", path, "error", err)
			return
		}
		b.usageStore = store
	})
	return b.usageStore
}

// startUsageScan folds new history in the background when no scan runs. It
// never blocks the caller (REQ-USG-008).
func (b *webBackend) startUsageScan() {
	store := b.usageIndex()
	if store == nil {
		return
	}
	b.usageMu.Lock()
	if b.usageScanning {
		b.usageMu.Unlock()
		return
	}
	b.usageScanning = true
	ctx, cancel := context.WithCancel(b.rootContext())
	b.usageCancel = cancel
	b.usageWG.Add(1)
	b.usageMu.Unlock()

	go func() {
		defer b.usageWG.Done()
		defer cancel()
		defer func() {
			b.usageMu.Lock()
			b.usageScanning = false
			b.usageScanDone = time.Now()
			b.usageCancel = nil
			b.usageMu.Unlock()
		}()
		userHome, _ := os.UserHomeDir()
		if err := store.Scan(ctx, usage.DefaultRoots(userHome, b.home)); err != nil {
			slog.Warn("web: scan usage history", "error", err)
		}
		b.foldRouterRows(ctx, store)
	}()
}

// stopUsageScan cancels a running scan and waits for it, so a daemon shutdown
// leaves no goroutine writing the index.
func (b *webBackend) stopUsageScan() {
	b.usageMu.Lock()
	cancel := b.usageCancel
	b.usageMu.Unlock()
	if cancel != nil {
		cancel()
	}
	b.usageWG.Wait()
}

// foldRouterRows adds the router call records newer than the stored cursor to
// the index (REQ-USG-004). Proxy calls are counted as router proxy rows
// (REQ-USG-014). Runtime account records are skipped: their history is counted
// from the runtime's own files. A missing router store is skipped silently.
func (b *webBackend) foldRouterRows(ctx context.Context, store *usage.Store) {
	st, err := b.routerStore()
	if err != nil {
		return
	}
	keyNames := map[string]string{}
	if keys, err := st.ListRouterKeys(ctx); err != nil {
		slog.Warn("web: list router keys for usage", "error", err)
	} else {
		for _, key := range keys {
			keyNames[key.ID] = key.Name
		}
	}
	cursor := store.RouterCursor()
	var rows []usage.Row
	var maxID int64
	before := int64(0)
	for {
		page, err := st.ListRouterCalls(ctx, routerdb.CallFilter{
			Limit:   routerdb.MaxCallsLimit,
			Before:  before,
			Outcome: routerdb.OutcomeOK,
		})
		if err != nil {
			slog.Warn("web: list router calls for usage", "error", err)
			return
		}
		done := false
		for _, call := range page.Calls {
			// The page is newest first, so the first record at or below the
			// cursor ends the fold.
			if call.ID <= cursor {
				done = true
				break
			}
			if call.ID > maxID {
				maxID = call.ID
			}
			kind := b.routerProviderKind(call.Provider)
			if runtimeProviderKind(kind) {
				continue
			}
			if row, ok := routerCallRow(call, kind, keyNames); ok {
				rows = append(rows, row)
			}
		}
		if done || page.NextBefore <= 0 {
			break
		}
		before = page.NextBefore
	}
	if maxID == 0 {
		return
	}
	store.AddRouterRows(rows, maxID)
}

// routerProviderKind returns the router's kind of a provider name, "" when the
// router or the provider is unknown.
func (b *webBackend) routerProviderKind(provider string) string {
	if b.rt == nil {
		return ""
	}
	r := b.rt.Router()
	if r == nil {
		return ""
	}
	kind, _ := r.Kind(provider)
	return kind
}

// runtimeProviderKind reports whether a router provider kind is an external
// runtime account, whose call the router does not price (REQ-USG-004).
func runtimeProviderKind(kind string) bool {
	return kind == core.ClaudeCodeKind || kind == core.AntigravityKind
}

// routerCallRow converts one router call record to a usage row. It reports
// false for the legacy runtime provider names, whose tokens are counted from
// the runtime's own history (REQ-USG-004). A call of source "proxy" is counted
// as a router proxy row (REQ-USG-014); kind is the router's provider kind and
// keyNames maps a proxy key id to its name.
func routerCallRow(call routerdb.Call, kind string, keyNames map[string]string) (usage.Row, bool) {
	if call.Provider == "claude-agent" || call.Provider == "claude-code" {
		return usage.Row{}, false
	}
	source := usage.SourceLana
	project := call.Agent
	if call.Source == "proxy" {
		source = usage.SourceProxy
		project = proxyProject(call.Agent, keyNames)
	}
	model := call.Model
	if kind == commandcode.Kind && !strings.HasPrefix(model, commandcode.Kind+"/") {
		model = commandcode.Kind + "/" + model
	}
	row := usage.Row{
		Hour:      call.At.UTC().Truncate(time.Hour).UnixMilli(),
		Source:    source,
		Session:   call.SessionID,
		Project:   project,
		Model:     model,
		Input:     max(call.InputTokens-call.CachedTokens, 0),
		CacheRead: call.CachedTokens,
		Output:    call.OutputTokens,
		Calls:     1,
	}
	if call.CostUSD != nil {
		row.CostUSD = *call.CostUSD
	} else if cost, ok := usage.TableCost(row.Model, row.Input, row.CacheRead, row.Output); ok {
		row.CostUSD = cost
		row.Priced = true
	} else {
		row.Unpriced = call.InputTokens + call.OutputTokens
	}
	return row, true
}

// proxyProject is the project of a proxy call: the proxy key's name, the key
// id when the key is gone, or "proxy" when the call has no key id.
func proxyProject(agent string, keyNames map[string]string) string {
	id := strings.TrimPrefix(agent, "proxy:")
	if id == agent || id == "" {
		return "proxy"
	}
	if name, ok := keyNames[id]; ok {
		return name
	}
	return id
}

// Usage implements web.UsageBackend (API-USG-001). It answers with what the
// index has and starts a background scan when the last one is old.
func (b *webBackend) Usage(ctx context.Context, q usage.Query) (usage.Payload, error) {
	store := b.usageIndex()
	if store == nil {
		return usage.Payload{}, errors.New("usage index is not available")
	}
	b.usageMu.Lock()
	done, scanning := b.usageScanDone, b.usageScanning
	b.usageMu.Unlock()
	if !scanning && (done.IsZero() || time.Since(done) > usageScanFresh) {
		b.startUsageScan()
	}

	workbenchSessions, err := workbench.ReadAgentSessions(b.home)
	if err != nil {
		slog.Warn("web: read workbench agent sessions", "error", err)
	}
	workbenchIDs := make(map[string]struct{}, len(workbenchSessions))
	for id := range workbenchSessions {
		workbenchIDs[id] = struct{}{}
	}
	envFn := usageEnvFunc(b.usageRuntimeSetIDs(ctx), workbenchIDs)

	q.Now, q.Loc = time.Now(), time.Local
	payload := store.Dashboard(q, envFn)
	payload.Scan = store.Progress()
	running, waiting, err := b.sessionStatusCounts(ctx, "")
	if err != nil {
		return usage.Payload{}, err
	}
	payload.Now = usage.NowStats{SessionsRunning: running, SessionsWaitingInput: waiting}
	return payload, nil
}

// usageRuntimeSetIDs returns the Lana runtime session ids, refreshed at most
// every usageRuntimeFresh and only over the events written since the last scan
// (REQ-USG-005). It never returns nil.
func (b *webBackend) usageRuntimeSetIDs(ctx context.Context) map[string]struct{} {
	b.usageRuntimeMu.Lock()
	defer b.usageRuntimeMu.Unlock()
	if b.usageRuntimeSets != nil && time.Since(b.usageRuntimeAt) < usageRuntimeFresh {
		return b.usageRuntimeSets
	}
	ids := make(map[string]struct{}, len(b.usageRuntimeSets))
	for id := range b.usageRuntimeSets {
		ids[id] = struct{}{}
	}
	if b.rt != nil {
		for event, err := range b.rt.ScanEvents(ctx, []string{core.KindSystemMessage}, b.usageRuntimeSince) {
			if err != nil {
				slog.Warn("web: scan runtime session ids", "error", err)
				break
			}
			if event.CreatedAt > b.usageRuntimeSince {
				b.usageRuntimeSince = event.CreatedAt
			}
			var message core.SystemMessage
			if json.Unmarshal(event.Payload, &message) != nil {
				continue
			}
			if message.Subtype == core.SystemSubtypeRuntime && message.ClaudeSessionID != "" {
				ids[message.ClaudeSessionID] = struct{}{}
			}
		}
	}
	b.usageRuntimeSets = ids
	b.usageRuntimeAt = time.Now()
	return ids
}

// usageEnvFunc resolves a row's environment (REQ-USG-005): a Lana row or a row
// with the Lana home flag is lana; a router proxy row is terminal; a Lana
// runtime session id is lana; a Workbench-recorded session id is workbench;
// anything else is terminal.
func usageEnvFunc(runtimeIDs, workbenchIDs map[string]struct{}) usage.EnvFunc {
	return func(row usage.Row) string {
		if row.Source == usage.SourceLana || row.LanaHome {
			return usage.EnvLana
		}
		if row.Source == usage.SourceProxy {
			return usage.EnvTerminal
		}
		if _, ok := runtimeIDs[row.Session]; ok {
			return usage.EnvLana
		}
		if _, ok := workbenchIDs[row.Session]; ok {
			return usage.EnvWorkbench
		}
		return usage.EnvTerminal
	}
}
