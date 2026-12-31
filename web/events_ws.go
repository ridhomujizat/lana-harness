package web

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/ridhomujizat/lana-harness/internal/devices"
)

const (
	eventsWSMaxMessage = 64 * 1024
	eventsWSMaxTopics  = 64
	eventsWSOutBuffer  = 256
	eventsWSMaxSSELine = 4 * 1024 * 1024
)

type eventWSCommand struct {
	Op    string `json:"op"`
	ID    string `json:"id"`
	Topic string `json:"topic"`
}

type eventWSFrame struct {
	ID    string `json:"id,omitempty"`
	Topic string `json:"topic,omitempty"`
	Event string `json:"event"`
	Data  any    `json:"data,omitempty"`
}

func (s *Server) registerEventWSRoutes() {
	s.Handle("GET /v1/events/ws", http.HandlerFunc(s.handleEventsWS))
}

// handleEventsWS multiplexes live dashboard streams (rooms, workflows, devices,
// workbench, workbench chat panes, and connected remote laptop streams) over a
// single WebSocket per browser tab so HTTP/1.1's 6-connection-per-origin limit
// is never exhausted.
func (s *Server) handleEventsWS(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != s.expectedOrigin(r) {
		writeAPIError(w, http.StatusForbidden, "forbidden_origin", "origin is not allowed")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(eventsWSMaxMessage)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	outCh := make(chan []byte, eventsWSOutBuffer)
	send := func(id, topic, event string, data any) bool {
		raw, err := json.Marshal(eventWSFrame{
			ID:    id,
			Topic: topic,
			Event: event,
			Data:  data,
		})
		if err != nil {
			return true
		}
		select {
		case outCh <- raw:
			return true
		case <-ctx.Done():
			return false
		default:
			// Slow consumer: drop this frame rather than deadlocking topic goroutines.
			return true
		}
	}

	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		hb := time.NewTicker(s.heartbeatInterval())
		defer hb.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopping():
				raw, _ := json.Marshal(eventWSFrame{Event: "shutdown", Data: struct{}{}})
				wctx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = conn.Write(wctx, websocket.MessageText, raw)
				wcancel()
				cancel()
				return
			case <-hb.C:
				pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					return
				}
			case msg := <-outCh:
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageText, msg)
				wcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	var (
		subMu sync.Mutex
		subs  = map[string]context.CancelFunc{}
		subWG sync.WaitGroup
	)
	cancelAll := func() {
		subMu.Lock()
		for id, fn := range subs {
			fn()
			delete(subs, id)
		}
		subMu.Unlock()
	}

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		var cmd eventWSCommand
		if err := json.Unmarshal(data, &cmd); err != nil {
			continue
		}
		id := strings.TrimSpace(cmd.ID)
		topic := strings.TrimSpace(cmd.Topic)
		if id == "" {
			id = topic
		}
		switch cmd.Op {
		case "sub":
			if topic == "" || id == "" {
				continue
			}
			subMu.Lock()
			if prev, exists := subs[id]; exists {
				prev()
				delete(subs, id)
			}
			if len(subs) >= eventsWSMaxTopics {
				subMu.Unlock()
				send(id, topic, "error", map[string]string{"message": "too many subscriptions"})
				continue
			}
			subCtx, subCancel := context.WithCancel(ctx)
			subs[id] = subCancel
			subMu.Unlock()

			subWG.Add(1)
			go func(subID, subTopic string, sc context.Context) {
				defer subWG.Done()
				defer func() {
					subMu.Lock()
					delete(subs, subID)
					subMu.Unlock()
				}()
				s.runEventWSTopic(sc, subID, subTopic, send)
			}(id, topic, subCtx)

		case "unsub":
			if id == "" {
				continue
			}
			subMu.Lock()
			if fn, ok := subs[id]; ok {
				fn()
				delete(subs, id)
			}
			subMu.Unlock()
		}
	}

	cancel()
	cancelAll()
	subWG.Wait()
	writeWG.Wait()
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

type eventWSSendFn func(id, topic, event string, data any) bool

func (s *Server) runEventWSTopic(ctx context.Context, id, topic string, send eventWSSendFn) {
	switch {
	case topic == "rooms":
		s.pumpWSRooms(ctx, id, topic, send)
	case topic == "workflows":
		s.pumpWSWorkflows(ctx, id, topic, send)
	case topic == "devices":
		s.pumpWSDevices(ctx, id, topic, send)
	case topic == "workbench":
		s.pumpWSWorkbench(ctx, id, topic, send)
	case strings.HasPrefix(topic, "workbench_chat:"):
		sessionID := strings.TrimPrefix(topic, "workbench_chat:")
		s.pumpWSWorkbenchChat(ctx, id, topic, sessionID, send)
	case strings.HasPrefix(topic, "coding_agents:"):
		chatID := strings.TrimPrefix(topic, "coding_agents:")
		s.pumpWSCodingAgents(ctx, id, topic, chatID, send)
	case strings.HasPrefix(topic, "remote_rooms:"):
		deviceID := strings.TrimPrefix(topic, "remote_rooms:")
		s.pumpWSRemoteSSE(ctx, id, topic, deviceID, devices.FeatureChats, "/v1/rooms/stream", send)
	case strings.HasPrefix(topic, "remote_workbench_chat:"):
		deviceID, sessionID, _ := strings.Cut(strings.TrimPrefix(topic, "remote_workbench_chat:"), ":")
		if sessionID == "" {
			send(id, topic, "error", map[string]string{"message": "workbench chat unavailable"})
			return
		}
		s.pumpWSRemoteSSE(ctx, id, topic, deviceID, devices.FeatureWorkbench,
			"/v1/workbench/sessions/"+url.PathEscape(sessionID)+"/chat/stream", send)
	case strings.HasPrefix(topic, "remote_workbench:"):
		deviceID := strings.TrimPrefix(topic, "remote_workbench:")
		s.pumpWSRemoteSSE(ctx, id, topic, deviceID, devices.FeatureWorkbench, "/v1/workbench/events", send)
	default:
		send(id, topic, "error", map[string]string{"message": "unknown topic"})
	}
}

func (s *Server) pumpWSRooms(ctx context.Context, id, topic string, send eventWSSendFn) {
	if s.backend == nil || s.roomHub == nil {
		send(id, topic, "error", map[string]string{"message": "rooms backend unavailable"})
		return
	}
	rows, err := s.computeRooms(ctx)
	if err != nil {
		send(id, topic, "error", map[string]string{"message": err.Error()})
		return
	}
	events, unsubscribe := s.roomHub.subscribe(rows)
	defer unsubscribe()

	send(id, topic, "ready", struct{}{})
	if !send(id, topic, "rooms", roomsResponse{Rooms: rows}) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			if !send(id, topic, ev.name, json.RawMessage(ev.data)) {
				return
			}
		}
	}
}

func (s *Server) pumpWSWorkflows(ctx context.Context, id, topic string, send eventWSSendFn) {
	backend := s.workflowsBackend()
	if backend == nil {
		send(id, topic, "error", map[string]string{"message": "workflows backend unavailable"})
		return
	}
	changes, unsubscribe := backend.Subscribe()
	defer unsubscribe()
	send(id, topic, "ready", struct{}{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case change, ok := <-changes:
			if !ok {
				return
			}
			if !send(id, topic, "changed", change) {
				return
			}
		}
	}
}

func (s *Server) pumpWSDevices(ctx context.Context, id, topic string, send eventWSSendFn) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Bus == nil {
		send(id, topic, "ready", struct{}{})
		<-ctx.Done()
		return
	}
	ch, unsub := rt.Bus.Subscribe()
	defer unsub()
	send(id, topic, "ready", struct{}{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !send(id, topic, ev.Type, ev.Data) {
				return
			}
		}
	}
}

func (s *Server) pumpWSWorkbench(ctx context.Context, id, topic string, send eventWSSendFn) {
	backend := s.workbenchBackend()
	if backend == nil {
		send(id, topic, "error", map[string]string{"message": "workbench backend unavailable"})
		return
	}
	events, err := backend.Subscribe(ctx)
	if err != nil {
		send(id, topic, "error", map[string]string{"message": err.Error()})
		return
	}
	bus, cancelBus := s.workbenchBus.subscribe()
	defer cancelBus()
	send(id, topic, "ready", struct{}{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case ev, ok := <-events:
			if !ok {
				send(id, topic, "error", map[string]string{"message": "workbench stream closed"})
				return
			}
			if !send(id, topic, ev.Type, s.decorateWorkbenchEvent(ev)) {
				return
			}
		case busEv, ok := <-bus:
			if !ok {
				return
			}
			if !send(id, topic, busEv.Type, busEv.Data) {
				return
			}
		}
	}
}

func (s *Server) pumpWSWorkbenchChat(ctx context.Context, id, topic, sessionID string, send eventWSSendFn) {
	backend := s.workbenchBackend()
	if backend == nil || sessionID == "" {
		send(id, topic, "error", map[string]string{"message": "workbench chat unavailable"})
		return
	}
	if _, err := backend.Get(ctx, sessionID); err != nil {
		send(id, topic, "error", map[string]string{"message": err.Error()})
		return
	}
	hub := s.getChatHub(sessionID)
	events := hub.Subscribe()
	defer hub.Unsubscribe(events)
	send(id, topic, "ready", struct{}{})
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopping():
			send(id, topic, "shutdown", struct{}{})
			return
		case update, ok := <-events:
			if !ok {
				return
			}
			if !send(id, topic, "chat", json.RawMessage(update)) {
				return
			}
		}
	}
}

func (s *Server) pumpWSRemoteSSE(ctx context.Context, id, topic, deviceID, requiredFeature, remotePath string, send eventWSSendFn) {
	rt := s.devicesRuntime()
	if rt == nil || rt.Store == nil || rt.Monitor == nil || rt.Client == nil || deviceID == "" {
		send(id, topic, "error", map[string]string{"message": "devices unavailable"})
		return
	}
	peer, ok := rt.Store.FindByID(deviceID)
	if !ok {
		send(id, topic, "error", map[string]string{"message": "linked laptop not found"})
		return
	}
	st, hasState := rt.Monitor.Get(deviceID)
	if !hasState || !st.Connected || st.Status != "online" {
		send(id, topic, "error", map[string]string{"message": "laptop offline"})
		return
	}
	if requiredFeature != "" && !devices.HasFeature(st.Features, requiredFeature) {
		send(id, topic, "error", map[string]string{"message": "feature missing"})
		return
	}
	ep, err := rt.Client.Transport(peer)
	if err != nil {
		send(id, topic, "error", map[string]string{"message": "laptop offline"})
		return
	}

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()

	// Cancel upstream remote SSE immediately when this laptop disconnects,
	// unlinks, or transitions offline (even if the browser hasn't sent unsub).
	if rt.Bus != nil {
		busCh, unsubBus := rt.Bus.Subscribe()
		defer unsubBus()
		// Re-check status after subscribing to eliminate any subscribe race.
		if cur, curOK := rt.Monitor.Get(deviceID); !curOK || !cur.Connected || cur.Status != "online" {
			send(id, topic, "error", map[string]string{"message": "laptop offline"})
			return
		}
		go func() {
			for {
				select {
				case <-streamCtx.Done():
					return
				case ev, ok := <-busCh:
					if !ok {
						return
					}
					if isDeviceDisconnectedEvent(ev, deviceID) {
						streamCancel()
						return
					}
				}
			}
		}()
	}

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, ep.BaseURL+remotePath, nil)
	if err != nil {
		send(id, topic, "error", map[string]string{"message": err.Error()})
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", devices.AuthScheme+" "+peer.SecretOut)

	client := &http.Client{Transport: ep.Transport}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			send(id, topic, "error", map[string]string{"message": "remote stream failed"})
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	// Force-close body on streamCtx cancellation so scanner.Scan unblocks at once.
	stopClose := context.AfterFunc(streamCtx, func() {
		_ = resp.Body.Close()
	})
	defer stopClose()

	if resp.StatusCode != http.StatusOK {
		send(id, topic, "error", map[string]string{"message": "remote stream refused"})
		return
	}

	send(id, topic, "ready", struct{}{})

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), eventsWSMaxSSELine)
	eventName := "message"
	var dataLines []string
	flush := func() bool {
		if streamCtx.Err() != nil {
			return false
		}
		if len(dataLines) == 0 {
			eventName = "message"
			return true
		}
		raw := strings.Join(dataLines, "\n")
		name := eventName
		eventName = "message"
		dataLines = dataLines[:0]
		if json.Valid([]byte(raw)) {
			return send(id, topic, name, json.RawMessage(raw))
		}
		return send(id, topic, name, raw)
	}
	for scanner.Scan() {
		if streamCtx.Err() != nil {
			break
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if !flush() {
				return
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, val, hasColon := strings.Cut(line, ":")
		if hasColon && strings.HasPrefix(val, " ") {
			val = val[1:]
		}
		switch field {
		case "event":
			eventName = val
		case "data":
			dataLines = append(dataLines, val)
		}
	}
	if ctx.Err() == nil {
		send(id, topic, "error", map[string]string{"message": "remote stream ended"})
	}
}
