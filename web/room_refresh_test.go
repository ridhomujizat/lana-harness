package web

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
)

func BenchmarkRoomRefresh(b *testing.B) {
	backend := newFakeWebBackend()
	backend.agents = nil
	payload, _ := json.Marshal(map[string]string{"call_id": "call", "text": strings.Repeat("x", 8192)})
	for i := range 8 {
		name := "agent" + strconv.Itoa(i)
		backend.agents = append(backend.agents, Agent{Name: name, Kind: "agent"})
		info := backend.addSession(core.SessionInfo{Agent: name, Channel: "web", UpdatedAt: 1000})
		for range 64 {
			backend.appendEvent(info.ID, core.SessionEvent{Kind: core.KindToolResult, Payload: payload})
		}
	}
	s := &Server{backend: backend}
	for _, scenario := range []struct {
		name     string
		selected map[string]bool
		cache    roomCache
	}{
		{"full", nil, nil}, {"warm", nil, make(roomCache)}, {"one", map[string]bool{"agent0": true}, make(roomCache)},
	} {
		b.Run(scenario.name, func(b *testing.B) {
			if _, err := s.refreshRooms(b.Context(), nil, scenario.cache); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := s.refreshRooms(b.Context(), scenario.selected, scenario.cache); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type observedRooms struct {
	*fakeWebBackend
	hooks  *core.Hooks
	reads  atomic.Int32
	counts atomic.Int32
	sub    *core.Subscription[core.SessionEvent]
}

func (f *observedRooms) SubscribeRoomEvents() *core.Subscription[core.SessionEvent] {
	f.sub = f.hooks.SessionEvent.Subscribe()
	return f.sub
}
func (f *observedRooms) Events(ctx context.Context, id string, seq int64) (EventPage, error) {
	f.reads.Add(1)
	return f.fakeWebBackend.Events(ctx, id, seq)
}
func (f *observedRooms) CountRoomUnread(ctx context.Context, name string, since int64) (int64, error) {
	f.counts.Add(1)
	return f.fakeWebBackend.CountRoomUnread(ctx, name, since)
}

func TestRoomRefreshCoalescesAndSharesChanges(t *testing.T) {
	f := &observedRooms{fakeWebBackend: newFakeWebBackend(), hooks: core.NewHooks()}
	f.agents = []Agent{{Name: "one", Kind: "agent"}, {Name: "two", Kind: "agent"}}
	for _, a := range f.agents {
		f.addSession(core.SessionInfo{ID: a.Name, Agent: a.Name, Channel: "web", UpdatedAt: 1000})
		f.appendEvent(a.Name, core.SessionEvent{Kind: core.KindUserMessage, Payload: json.RawMessage(`{"text":"old"}`)})
	}
	s, _, _ := newLoggedInSessionServer(t, f)
	h := s.roomHub
	_, a, stopA, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stopA()
	_, b, stopB, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stopB()
	if f.reads.Load() != 2 {
		t.Fatalf("initial history reads = %d", f.reads.Load())
	}
	f.counts.Store(0)
	message, _ := json.Marshal(core.AssistantMessage{Content: []core.ContentBlock{{Kind: core.BlockText, Text: "fresh"}}})
	f.appendEvent("one", core.SessionEvent{Kind: core.KindAssistantMessage, Payload: message, CreatedAt: time.Now().UnixMilli()})
	for range 20 {
		f.hooks.SessionEvent.Publish(core.SessionEvent{SessionID: "one"})
	}
	next := func(ch <-chan roomEvent) roomJSON {
		t.Helper()
		select {
		case e := <-ch:
			var row roomJSON
			if err := json.Unmarshal(e.data, &row); err != nil {
				t.Fatal(err)
			}
			return row
		case <-time.After(2 * time.Second):
			t.Fatal("no update")
		}
		return roomJSON{}
	}
	for _, ch := range []<-chan roomEvent{a, b} {
		row := next(ch)
		if row.Name != "one" || row.LastMessage == nil || row.LastMessage.Preview != "fresh" || row.Unread != 1 {
			t.Fatalf("unexpected update %+v", row)
		}
	}
	if f.counts.Load() != 1 || f.reads.Load() != 3 {
		t.Fatalf("counts %d, reads %d", f.counts.Load(), f.reads.Load())
	}
	stopA()
	if _, err := f.SetRoomRead(t.Context(), "one", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	h.changed("one")
	if row := next(b); row.Unread != 0 || row.Name != "one" || f.reads.Load() != 3 {
		t.Fatalf("read mark %+v, reads %d", row, f.reads.Load())
	}
	stopB()
	for deadline := time.Now().Add(time.Second); !f.sub.Closed(); {
		if time.Now().After(deadline) {
			t.Fatal("subscription leaked")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRoomRefreshReconcilesMissedWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &observedRooms{fakeWebBackend: newFakeWebBackend(), hooks: core.NewHooks()}
		f.agents = []Agent{{Name: "one", Kind: "agent"}}
		f.addSession(core.SessionInfo{ID: "one", Agent: "one", Channel: "web", UpdatedAt: 1000})
		f.appendEvent("one", core.SessionEvent{Kind: core.KindToolResult, Payload: json.RawMessage(`{}`)})
		h := newRoomHub(&Server{backend: f})
		_, events, stop, err := h.open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		synctest.Wait()
		time.Sleep(29 * time.Second)
		synctest.Wait()
		if f.counts.Load() != 1 {
			t.Fatalf("idle refreshes before fallback: %d", f.counts.Load()-1)
		}
		if err := f.SetRoomPinned(t.Context(), "one", 123); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		select {
		case e := <-events:
			var row roomJSON
			if err := json.Unmarshal(e.data, &row); err != nil || row.PinnedAt != 123 || f.reads.Load() != 1 || f.counts.Load() != 2 {
				t.Fatalf("fallback %v %+v reads %d", err, row, f.reads.Load())
			}
		default:
			t.Fatal("missed external change")
		}
	})
}
