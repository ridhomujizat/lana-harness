package web

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

type roomEventSource interface {
	SubscribeRoomEvents() *core.Subscription[core.SessionEvent]
}

// Register before reading, so a write during the initial snapshot cannot
// fall in the gap before the first subscription.
func (h *roomHub) open(ctx context.Context) ([]roomJSON, <-chan roomEvent, func(), error) {
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	events, cancel := h.subscribe(nil)
	h.mu.Lock()
	cache := h.cache
	h.mu.Unlock()
	rows, err := h.s.refreshRooms(ctx, nil, cache)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	h.mu.Lock()
	if len(h.subs) == 1 {
		for _, row := range rows {
			if data, err := json.Marshal(row); err == nil {
				h.last[row.Name] = string(data)
			}
		}
	}
	h.mu.Unlock()
	return rows, events, cancel, nil
}

// Room metadata writes do not append a session event. Never block a
// request on the stream. A full queue is reconciled by the safety timer.
func (h *roomHub) changed(name string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		select {
		case h.changes <- name:
		default:
		}
	}
}

// Forward IDs only. Empty means the runtime dropped events and the hub
// should reconcile every room. Release the subscription on disconnect.
func forwardRoomEvents(ctx context.Context, sub *core.Subscription[core.SessionEvent], ids chan<- string) {
	defer sub.Close()
	defer close(ids)
	for {
		e, err := sub.Recv(ctx)
		if err != nil {
			return
		}
		select {
		case ids <- e.Value.SessionID:
		case <-ctx.Done():
			return
		}
	}
}

// Each session costs one lookup per batch, regardless of the number of
// appended events. Child activity may also change the root room's presence.
func (h *roomHub) affected(ctx context.Context, agents, sessions map[string]bool) map[string]bool {
	if sessions[""] {
		return nil
	}
	for id := range sessions {
		info, err := lookupSessionInfo(ctx, h.s.backend, id)
		if err != nil {
			return nil
		}
		if core.IsChatHiddenChannel(info.Channel) {
			continue
		}
		agents[info.Agent] = true
		if info.ParentSessionID == "" {
			continue
		}
		root := sessionRoot(ctx, h.s.backend, info.ParentSessionID)
		parent, err := lookupSessionInfo(ctx, h.s.backend, root)
		if err != nil {
			return nil
		}
		agents[parent.Agent] = true
	}
	return agents
}

func (h *roomHub) loop(stop <-chan struct{}, changes <-chan string, sub *core.Subscription[core.SessionEvent], interval time.Duration, cache roomCache) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ids chan string
	fallback := interval
	if sub != nil {
		ids = make(chan string)
		go forwardRoomEvents(ctx, sub, ids)
		// Reconcile external writes, config changes and rolling time windows.
		if interval == defaultRoomTickInterval {
			fallback = 30 * time.Second
		}
	}
	ticker := time.NewTicker(fallback)
	defer ticker.Stop()

	agents := map[string]bool{}
	sessions := map[string]bool{}
	var flush <-chan time.Time
	for {
		select {
		case <-stop:
			return
		case <-h.s.stopping():
			return
		case name := <-changes:
			agents[name] = true
		case id, ok := <-ids:
			if !ok {
				ids = nil
				ticker.Reset(interval)
			}
			sessions[id] = true
		case <-ticker.C:
			h.refresh(ctx, stop, nil, cache)
			clear(sessions)
			clear(agents)
			flush = nil
			continue
		case <-flush:
			selected := h.affected(ctx, agents, sessions)
			if selected == nil || len(selected) > 0 {
				h.refresh(ctx, stop, selected, cache)
			}
			clear(sessions)
			clear(agents)
			flush = nil
			continue
		}
		// A fixed window coalesces bursts without starving busy rooms.
		if flush == nil {
			flush = time.After(250 * time.Millisecond)
		}
	}
}
