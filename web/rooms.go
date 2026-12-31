package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/avatar"
	"github.com/ridhomujizat/lana-harness/internal/toolfmt"
)

const (
	// Polling cadence for backends without session notifications (API-ROOM-005).
	defaultRoomTickInterval = 1500 * time.Millisecond
	// roomPreviewLimit is the maximum length of a room's last-message preview
	// (API-ROOM-001).
	roomPreviewLimit = 140
	// roomLabelLimit is the maximum length of a presence label (REQ-ROOM-006).
	roomLabelLimit = 80
	// defaultSegmentLimit and maxSegmentLimit follow API-ROOM-002.
	defaultSegmentLimit = 5
	maxSegmentLimit     = 20
	// roomOnlineWindowMS is the activity window of the online state (REQ-ROOM-006,
	// Q-002).
	roomOnlineWindowMS = int64(6 * 60 * 60 * 1000)
	// roomWorkingScan is how many recent sessions the presence scan looks at.
	roomWorkingScan = 20
	// roomSubscriberBuffer is the per-stream queue of room events; a subscriber
	// whose buffer is full is dropped and reconnects (API-ROOM-005).
	roomSubscriberBuffer = 16
	roomSendBody         = 1 << 20
	roomWeekMS           = int64(7 * 24 * 60 * 60 * 1000)
)

// Project room send errors (spec 94). The runtime wraps these when it refuses
// a project session; the handler maps them to 409 codes.
var (
	// ErrProjectArchived reports that the target project is archived
	// (REQ-PJ-009).
	ErrProjectArchived = errors.New("project is archived")
	// ErrFolderMissing reports that the project folder is missing (REQ-PJ-011).
	ErrFolderMissing = errors.New("project folder is missing")
	// ErrNotInProject reports that the agent is not a lead or member of the
	// project.
	ErrNotInProject = errors.New("agent is not in the project")
	// errProjectsUnavailable reports that the backend has no project session
	// port; the handler answers 503 projects_unavailable.
	errProjectsUnavailable = errors.New("projects are not available")
)

// ProjectSessionCreator is an optional Backend extension that creates a
// top-level session in a project folder (spec 94). The runtime implements it.
type ProjectSessionCreator interface {
	CreateProjectSession(ctx context.Context, agent, project string) (core.SessionInfo, error)
}

// presenceJSON is the shared presence object of API-ROOM-001 (REQ-ROOM-006).
type presenceJSON struct {
	State     string `json:"state"`
	Label     string `json:"label"`
	Since     int64  `json:"since"`
	SessionID string `json:"session_id"`
	// Project is the project of the session named by session_id, "" when there
	// is none (spec 94).
	Project string `json:"project,omitempty"`
	// ProjectAgent is the agent of the root session of the project chat, set
	// together with Project and only when Project is non-empty.
	ProjectAgent string `json:"project_agent,omitempty"`
	// ProjectSessionID is the id of the root session of the project chat, set
	// together with Project and only when Project is non-empty.
	ProjectSessionID string `json:"project_session_id,omitempty"`
}

// roomMessageJSON is the last_message object of API-ROOM-001.
type roomMessageJSON struct {
	Role      string `json:"role"`
	Agent     string `json:"agent"`
	Preview   string `json:"preview"`
	At        int64  `json:"at"`
	SessionID string `json:"session_id"`
	Channel   string `json:"channel"`
}

// roomJSON is one row of API-ROOM-001.
type roomJSON struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// Can names what an agent can do (spec 47 team work); empty for a team.
	Can []string `json:"can"`
	// Mode is a team's conversation mode, "group" or "lead"; empty for an
	// agent.
	Mode string `json:"mode,omitempty"`
	// DisplayName is the human name shown in the UI, "" when unset.
	DisplayName string `json:"display_name"`
	Color       string `json:"color"`
	// Avatar is the avatar the room shows, never empty, and AvatarSource
	// "saved" or "default" (spec 62, API-PXA-005).
	Avatar       avatar.Document `json:"avatar"`
	AvatarSource string          `json:"avatar_source"`
	Members      []string        `json:"members"`
	Lead         string          `json:"lead"`
	// Presence is derived, never stored (REQ-ROOM-006).
	Presence     presenceJSON     `json:"presence"`
	LastMessage  *roomMessageJSON `json:"last_message"`
	Unread       int64            `json:"unread"`
	Turns7d      int64            `json:"turns_7d"`
	LastActiveAt int64            `json:"last_active_at"`
	// ArchivedAt and ClearedAt are the room's stored state, 0 when unset
	// (REQ-ARC-004).
	ArchivedAt int64 `json:"archived_at"`
	ClearedAt  int64 `json:"cleared_at"`
	// PinnedAt is when the room was pinned to the sidebar, 0 when it is not
	// (spec 100 REQ-PIN-003).
	PinnedAt int64 `json:"pinned_at"`
}

type roomsResponse struct {
	Rooms []roomJSON `json:"rooms"`
}

// segmentJSON is one segment of API-ROOM-002.
type segmentJSON struct {
	SessionID string `json:"session_id"`
	Channel   string `json:"channel"`
	Address   string `json:"address"`
	Project   string `json:"project,omitempty"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	TurnCount int64  `json:"turn_count"`
	Status    string `json:"status"`
}

type segmentsResponse struct {
	Segments []segmentJSON `json:"segments"`
	HasMore  bool          `json:"has_more"`
}

type roomSendResponse struct {
	SessionID string `json:"session_id"`
	Created   bool   `json:"created"`
	Turn      string `json:"turn"`
	TurnID    string `json:"turn_id,omitempty"`
}

type roomReadResponse struct {
	ReadAt int64 `json:"read_at"`
}

// roomArchiveResponse is the answer of POST /v1/rooms/{name}/archive
// (REQ-ARC-002).
type roomArchiveResponse struct {
	ArchivedAt int64 `json:"archived_at"`
}

// roomPinResponse is the answer of POST /v1/rooms/{name}/pin (spec 100).
type roomPinResponse struct {
	PinnedAt int64 `json:"pinned_at"`
}

// roomClearResponse is the answer of POST /v1/rooms/{name}/clear (REQ-ARC-003).
type roomClearResponse struct {
	ClearedAt int64 `json:"cleared_at"`
	Previous  int64 `json:"previous"`
}

// openRequest is one open approval or question as the room presence needs it
// (REQ-ROOM-006). SessionID is the session that opened the request; Agent is
// the child-session tag when the request belongs to a descendant (empty
// otherwise).
type openRequest struct {
	Kind      string
	SessionID string
	Agent     string
	Tool      string
	Since     int64
}

// registerRoomRoutes registers API-ROOM-001 through API-ROOM-005 through Handle
// so the auth, Host, Origin, and CSRF checks apply.
func (s *Server) registerRoomRoutes() {
	s.Handle("GET /v1/rooms", http.HandlerFunc(s.handleListRooms))
	s.Handle("GET /v1/rooms/stream", http.HandlerFunc(s.handleRoomsStream))
	s.Handle("GET /v1/rooms/{name}/segments", http.HandlerFunc(s.handleRoomSegments))
	s.Handle("POST /v1/rooms/{name}/messages", http.HandlerFunc(s.handleRoomSend))
	s.Handle("POST /v1/rooms/{name}/attachments", http.HandlerFunc(s.handleRoomAttachments))
	s.Handle("POST /v1/rooms/{name}/read", http.HandlerFunc(s.handleRoomRead))
	s.Handle("POST /v1/rooms/{name}/archive", http.HandlerFunc(s.handleRoomArchive))
	s.Handle("POST /v1/rooms/{name}/pin", http.HandlerFunc(s.handleRoomPin))
	s.Handle("POST /v1/rooms/{name}/clear", http.HandlerFunc(s.handleRoomClear))
}

// handleListRooms serves API-ROOM-001 (REQ-ROOM-001, REQ-ROOM-005,
// REQ-ROOM-006).
func (s *Server) handleListRooms(w http.ResponseWriter, r *http.Request) {
	if s.backend == nil {
		s.backendOrError(w)
		return
	}
	rows, err := s.computeRooms(r.Context())
	if err != nil {
		s.logger.Error("web: rooms list", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, roomsResponse{Rooms: rows})
}

// handleRoomSegments serves API-ROOM-002 (REQ-ROOM-002).
func (s *Server) handleRoomSegments(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	if !roomExists(backend, name) {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	limit, before, err := parseSegmentQuery(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	state, err := s.roomState(r.Context(), backend, name)
	if err != nil {
		s.writeBackendError(w, "room segments", err)
		return
	}
	filter := core.SessionFilter{
		Agent:           name,
		TopLevelOnly:    true,
		ExcludeChannels: core.ChatHiddenChannels(),
		Before:          before,
		Limit:           limit + 1,
	}
	// Spec 94: ?project=<id> keeps that project's segments and
	// ?project=none keeps the no-project ones. A room clear only concerns the
	// no-project sessions, so a project segment list is not cut at cleared_at.
	switch project := r.URL.Query().Get("project"); project {
	case "":
		filter.UpdatedAfter = state.ClearedAt
	case "none":
		filter.NoProject = true
		filter.UpdatedAfter = state.ClearedAt
	default:
		filter.Project = project
	}
	sessions, err := backend.ListAgentSessions(r.Context(), filter)
	if err != nil {
		s.writeBackendError(w, "room segments", err)
		return
	}
	// The page is the limit most recently active segments; the store already
	// returns them newest first (API-ROOM-002).
	hasMore := len(sessions) > limit
	if hasMore {
		sessions = sessions[:limit]
	}
	// The page is returned in ascending updated_at order, ties by created_at
	// then id, so the newest-active segment is last (API-ROOM-002).
	sort.SliceStable(sessions, func(i, j int) bool {
		a, b := sessions[i], sessions[j]
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt < b.UpdatedAt
		}
		if a.CreatedAt != b.CreatedAt {
			return a.CreatedAt < b.CreatedAt
		}
		return a.ID < b.ID
	})
	segments := make([]segmentJSON, 0, len(sessions))
	for _, info := range sessions {
		status := info.Status
		if status == "" {
			status = SessionStatusIdle
		}
		segments = append(segments, segmentJSON{
			SessionID: info.ID,
			Channel:   info.Channel,
			Address:   info.Address,
			Project:   info.Project,
			CreatedAt: info.CreatedAt,
			UpdatedAt: info.UpdatedAt,
			TurnCount: info.TurnCount,
			Status:    status,
		})
	}
	writeJSON(w, http.StatusOK, segmentsResponse{Segments: segments, HasMore: hasMore})
}

// handleRoomSend serves API-ROOM-003 (REQ-ROOM-003, REQ-ROOM-008).
func (s *Server) handleRoomSend(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	room, ok := findRoom(backend, name)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	var body struct {
		Text        *string  `json:"text"`
		Attachments []string `json:"attachments"`
		NewTopic    bool     `json:"new_topic"`
		SessionID   string   `json:"session_id"`
		ReplyTo     *int64   `json:"reply_to"`
		// Discuss asks the lead to open a discussion (API-RDS-013).
		Discuss bool `json:"discuss"`
		// Project is the project of the target session; omitted or "" targets
		// a no-project session (spec 94).
		Project *string `json:"project"`
	}
	if !decodeJSONObject(w, r, roomSendBody, &body) {
		return
	}
	text := ""
	if body.Text != nil {
		text = *body.Text
	}
	if len(body.Attachments) == 0 && strings.TrimSpace(text) == "" {
		writeAPIError(w, http.StatusBadRequest, "empty_message", "message text must not be blank")
		return
	}
	note := roomMentionNote(room, text)
	if body.Discuss && room.Kind == "team" {
		note = strings.TrimSpace(note + "\n" + core.DiscussRequestNote)
	}

	state, err := s.roomState(r.Context(), backend, name)
	if err != nil {
		s.writeBackendError(w, "room send", err)
		return
	}

	// One create per room: the mutex guards "find or create the current web
	// session" (design §Concurrency).
	unlock := s.lockRoom(name)
	defer unlock()

	// A project rail selection targets that exact topic. Never fall back to
	// another conversation if the requested session is stale or mismatched.
	// A no-project conversation accepts a session_id when the session belongs
	// to the room and its project is "" (spec 94, 1B).
	sessionID := body.SessionID
	created := false
	project := ""
	if body.Project != nil {
		project = *body.Project
	}
	if sessionID != "" {
		if body.NewTopic {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "session_id requires an existing project topic")
			return
		}
		session, lookupErr := backend.Session(r.Context(), sessionID)
		if lookupErr != nil {
			s.writeBackendError(w, "room topic", lookupErr)
			return
		}
		if session.ID != sessionID || session.Agent != name || session.Project != project ||
			session.Channel != "web" || session.Address != "owner" || session.ParentSessionID != "" ||
			(project == "" && state.ClearedAt > 0 && session.CreatedAt <= state.ClearedAt) {
			writeAPIError(w, http.StatusConflict, "topic_unavailable", "This topic is unavailable. Start a new chat in this project.")
			return
		}
	} else {
		sessionID, created, err = s.roomWebSession(r.Context(), backend, room, body.NewTopic, state.ClearedAt, project)
	}
	if err != nil {
		if project != "" && s.writeRoomProjectError(w, err) {
			return
		}
		s.writeBackendError(w, "room send", err)
		return
	}
	result, ok := s.sendSessionMessage(w, r, backend, sessionID, messageBody{Text: body.Text, Attachments: body.Attachments, ReplyTo: body.ReplyTo}, note)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, roomSendResponse{
		SessionID: sessionID,
		Created:   created,
		Turn:      result.Turn,
		TurnID:    result.TurnID,
	})
}

// handleRoomRead serves API-ROOM-004 (REQ-ROOM-005).
func (s *Server) handleRoomRead(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	if !roomExists(backend, name) {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	readAt, err := backend.SetRoomRead(r.Context(), name, time.Now().UnixMilli())
	if err != nil {
		s.writeBackendError(w, "room read", err)
		return
	}
	s.roomHub.changed(name)
	writeJSON(w, http.StatusOK, roomReadResponse{ReadAt: readAt})
}

// mainAgentName is the chat that can never be archived (REQ-ARC-002).
const mainAgentName = "lana"

// handleRoomArchive serves POST /v1/rooms/{name}/archive (REQ-ARC-002).
func (s *Server) handleRoomArchive(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	if !roomExists(backend, name) {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	var body struct {
		Archived any `json:"archived"`
	}
	if !decodeJSONObject(w, r, roomSendBody, &body) {
		return
	}
	archived, ok := body.Archived.(bool)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_body", "archived must be a boolean")
		return
	}
	if archived && name == mainAgentName {
		writeAPIError(w, http.StatusConflict, "room_not_archivable", "the main agent cannot be archived")
		return
	}
	at := int64(0)
	if archived {
		at = time.Now().UnixMilli()
	}
	if err := backend.SetRoomArchived(r.Context(), name, at); err != nil {
		s.writeBackendError(w, "room archive", err)
		return
	}
	s.roomHub.changed(name)
	writeJSON(w, http.StatusOK, roomArchiveResponse{ArchivedAt: at})
}

// handleRoomPin serves POST /v1/rooms/{name}/pin (spec 100 REQ-PIN-003).
func (s *Server) handleRoomPin(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	if !roomExists(backend, name) {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	var body struct {
		Pinned any `json:"pinned"`
	}
	if !decodeJSONObject(w, r, roomSendBody, &body) {
		return
	}
	pinned, ok := body.Pinned.(bool)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_body", "pinned must be a boolean")
		return
	}
	at := int64(0)
	if pinned {
		at = time.Now().UnixMilli()
	}
	if err := backend.SetRoomPinned(r.Context(), name, at); err != nil {
		s.writeBackendError(w, "room pin", err)
		return
	}
	s.roomHub.changed(name)
	writeJSON(w, http.StatusOK, roomPinResponse{PinnedAt: at})
}

// handleRoomClear serves POST /v1/rooms/{name}/clear (REQ-ARC-003). An empty
// body clears the room now; {"restore": n} undoes a clear.
func (s *Server) handleRoomClear(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	if !roomExists(backend, name) {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	var body struct {
		Restore *int64 `json:"restore"`
	}
	if !decodeJSONObject(w, r, roomSendBody, &body) {
		return
	}
	if body.Restore != nil {
		state, err := s.roomState(r.Context(), backend, name)
		if err != nil {
			s.writeBackendError(w, "room clear", err)
			return
		}
		restore := *body.Restore
		if restore < 0 || restore > state.ClearedAt {
			writeAPIError(w, http.StatusBadRequest, "invalid_restore", "restore must be between 0 and the current cleared_at")
			return
		}
		previous, err := backend.SetRoomCleared(r.Context(), name, restore)
		if err != nil {
			s.writeBackendError(w, "room clear", err)
			return
		}
		s.roomHub.changed(name)
		writeJSON(w, http.StatusOK, roomClearResponse{ClearedAt: restore, Previous: previous})
		return
	}
	now := time.Now().UnixMilli()
	previous, err := backend.SetRoomCleared(r.Context(), name, now)
	if err != nil {
		s.writeBackendError(w, "room clear", err)
		return
	}
	// A clear also moves read_at forward to now (REQ-ARC-003).
	if _, err := backend.SetRoomRead(r.Context(), name, now); err != nil {
		s.writeBackendError(w, "room clear", err)
		return
	}
	s.roomHub.changed(name)
	writeJSON(w, http.StatusOK, roomClearResponse{ClearedAt: now, Previous: previous})
}

// roomState reads one room's read, archive, and clear state (REQ-ARC-004). A
// room with no stored row reads as the zero state.
func (s *Server) roomState(ctx context.Context, backend Backend, name string) (core.RoomState, error) {
	states, err := backend.RoomStates(ctx)
	if err != nil {
		return core.RoomState{}, err
	}
	return states[name], nil
}

// computeRooms builds one row per configured agent and team. The hub and the
// list handler share it so the two cannot drift (API-ROOM-001).
func (s *Server) computeRooms(ctx context.Context) ([]roomJSON, error) {
	return s.refreshRooms(ctx, nil, nil)
}

// A nil selection reconciles every room, including time-dependent counts.
func (s *Server) refreshRooms(ctx context.Context, selected map[string]bool, cache roomCache) ([]roomJSON, error) {
	if s.backend == nil {
		return nil, errors.New("backend is not configured")
	}
	now := time.Now().UnixMilli()
	agents := s.backend.Agents()
	meta := s.roomAgentMeta(ctx)
	waiting := s.roomWaiting(ctx)
	// One state read for the whole list; the stream shares it (REQ-ARC-004).
	states, err := s.backend.RoomStates(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]roomJSON, 0, len(agents))
	for _, agent := range agents {
		if selected != nil && !selected[agent.Name] {
			continue
		}
		row, err := s.cachedRoomRow(ctx, agent, meta, waiting, states[agent.Name], now, cache)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	sortRoomRows(rows)
	return rows, nil
}

// agentMeta is the configured title, display name, and color of an agent
// (API-ROOM-006).
type agentMeta struct {
	title       string
	displayName string
	color       string
	mode        string
}

// roomAgentMeta reads the [agents.<name>] tables for the title and color, the
// same way handleAgents does. A missing store leaves the derived color.
func (s *Server) roomAgentMeta(ctx context.Context) map[string]agentMeta {
	meta := map[string]agentMeta{}
	if s.configStore == nil {
		return meta
	}
	file, err := s.configStore.ConfigFile(ctx)
	if err != nil || !file.Exists {
		return meta
	}
	tables, err := parseAgentTables(file.Raw)
	if err != nil {
		return meta
	}
	for name, table := range tables {
		record := agentRecordFromMap(table)
		meta[name] = agentMeta{title: record.Title, displayName: record.DisplayName, color: record.Color}
	}
	// Spec 47: a team's display_name names its room.
	if document, err := parseTeamDocument(file.Raw); err == nil {
		for name, table := range document.Teams {
			meta[name] = agentMeta{displayName: mapAgentString(table, "display_name"), mode: mapAgentString(table, "mode")}
		}
	}
	return meta
}

// roomRow builds one API-ROOM-001 row.
func (s *Server) roomRow(ctx context.Context, agent Agent, meta map[string]agentMeta, waiting map[string]presenceJSON, state core.RoomState, now int64) (roomJSON, error) {
	return s.cachedRoomRow(ctx, agent, meta, waiting, state, now, nil)
}

func (s *Server) cachedRoomRow(ctx context.Context, agent Agent, meta map[string]agentMeta, waiting map[string]presenceJSON, state core.RoomState, now int64, cache roomCache) (roomJSON, error) {
	row := roomJSON{
		Name:       agent.Name,
		Kind:       "agent",
		Can:        nonNilStrings(agent.Can),
		Members:    []string{},
		Color:      core.ResolveAgentColor(agent.Name, ""),
		ArchivedAt: state.ArchivedAt,
		ClearedAt:  state.ClearedAt,
		PinnedAt:   state.PinnedAt,
	}
	if agent.Kind == "team" {
		// A team row shows the description as its title and the brand color
		// (API-ROOM-001, API-ROOM-007).
		row.Kind = "team"
		row.Title = agent.Description
		row.Color = "brand"
		row.Lead = agent.Lead
		row.Members = nonNilStrings(agent.Members)
		row.Avatar, row.AvatarSource = avatar.DefaultFor(agent.Name, row.Color), avatar.Default
		row.Mode = core.TeamModeGroup
		if m, ok := meta[agent.Name]; ok {
			row.DisplayName = m.displayName
			if m.mode == core.TeamModeLead {
				row.Mode = core.TeamModeLead
			}
		}
	} else {
		if m, ok := meta[agent.Name]; ok {
			row.Title = m.title
			row.DisplayName = m.displayName
			row.Color = core.ResolveAgentColor(agent.Name, m.color)
		}
		row.Avatar, row.AvatarSource = s.agentAvatar(agent.Name, row.Color)
	}

	// Presence is agent-wide: it covers project work too. The preview,
	// last_active_at, and unread are the room's own no-project chat only.
	anySession, err := s.roomSummary(ctx, agent.Name, false, cache)
	if err != nil {
		return roomJSON{}, err
	}
	chat := anySession
	if anySession.info.Project != "" {
		chat, err = s.roomSummary(ctx, agent.Name, true, cache)
		if err != nil {
			return roomJSON{}, err
		}
	}
	if chat.info.ID != "" {
		row.LastActiveAt = chat.info.UpdatedAt
		// A message at or before the clear is no longer a preview
		// (REQ-ARC-004). An uncleared room keeps every message.
		if last := chat.last; last != nil && (state.ClearedAt == 0 || last.At > state.ClearedAt) {
			row.LastMessage = last
		}
	}

	// Unread counts events after the later of the read mark and the clear
	// (REQ-ARC-004). A room never read and never cleared counts only the last
	// day, so old history does not show as hundreds of new messages.
	base := state.ReadAt
	if state.ClearedAt > base {
		base = state.ClearedAt
	}
	if base == 0 {
		base = now - (24 * time.Hour).Milliseconds()
	}
	unread, err := s.backend.CountRoomUnread(ctx, agent.Name, base)
	if err != nil {
		return roomJSON{}, err
	}
	row.Unread = unread
	turns, err := s.backend.CountAgentEvents(ctx, agent.Name, []string{core.KindTurnEnd}, now-roomWeekMS, false)
	if err != nil {
		return roomJSON{}, err
	}
	row.Turns7d = turns
	row.Presence = s.roomPresence(ctx, agent.Name, anySession, waiting, now)
	return row, nil
}

// Keep only the newest projection per agent and scope, never the event
// payloads. The stream loop owns the cache and drops it on disconnect.
type roomScope struct {
	agent     string
	noProject bool
}
type roomSummary struct {
	info             core.SessionInfo
	active, question bool
	last             *roomMessageJSON
	failed           bool
	problem          string
	activity         string
	since            int64
}
type roomCache map[roomScope]roomSummary

func (s *Server) roomSummary(ctx context.Context, name string, noProject bool, cache roomCache) (roomSummary, error) {
	key := roomScope{name, noProject}
	sessions, err := s.backend.ListAgentSessions(ctx, core.SessionFilter{Agent: name, TopLevelOnly: true, NoProject: noProject, ExcludeChannels: core.ChatHiddenChannels(), Limit: 1})
	if err != nil {
		return roomSummary{}, err
	}
	if len(sessions) == 0 {
		delete(cache, key)
		return roomSummary{}, nil
	}
	info := sessions[0]
	r := roomSummary{info: info}
	if !noProject {
		r.active = s.backend.TurnActive(info.ID)
		r.question = s.questions != nil && s.questions.hasOpenQuestion(info.ID)
	}
	if prev, ok := cache[key]; ok && info.LastSeq > 0 && prev.info == info && prev.active == r.active && prev.question == r.question {
		return prev, nil
	}
	page, err := s.backend.Events(ctx, info.ID, 0)
	if err != nil {
		return roomSummary{}, err
	}
	if info.Project == "" {
		r.last = s.roomLastMessage(info, page.Events)
	}
	if r.active && info.Status == SessionStatusRunning {
		r.activity, r.since = runningLabel(info, page.Events)
	}
	if !noProject && !r.active && !r.question && info.Status != SessionStatusRunning {
		status, preview := sessionStatusPreview(info, page.Events, false, false, false)
		if status == SessionStatusFailed {
			r.failed = true
			r.problem = preview
		}
	}
	if cache != nil && page.LastSeq == info.LastSeq {
		cache[key] = r
	}
	return r, nil
}

// Keep the room preview in sync with CountRoomUnread. Tool preambles belong
// to the live turn, even when the model supplies text alongside the call.
func roomReplyText(raw json.RawMessage) string {
	var msg core.AssistantMessage
	if json.Unmarshal(raw, &msg) != nil || msg.Passed || msg.StopReason == "tool_use" {
		return ""
	}
	for _, block := range msg.Content {
		if block.Kind == core.BlockToolUse {
			return ""
		}
	}
	return assistantText(msg.Content)
}

// roomLastMessage returns the newest user or assistant message of a session,
// with runtime notes hidden (API-ROOM-001).
func (s *Server) roomLastMessage(info core.SessionInfo, events []core.SessionEvent) *roomMessageJSON {
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		switch event.Kind {
		case core.KindUserMessage:
			var payload core.UserMessage
			if json.Unmarshal(event.Payload, &payload) != nil || payload.Runtime {
				continue
			}
			text := userMessageText(payload)
			if text == "" {
				continue
			}
			return &roomMessageJSON{Role: "user", Agent: info.Agent, Preview: roomPreview(text), At: event.CreatedAt, SessionID: info.ID, Channel: info.Channel}
		case core.KindAssistantMessage:
			text := roomReplyText(event.Payload)
			if text == "" {
				continue
			}
			return &roomMessageJSON{Role: "assistant", Agent: info.Agent, Preview: roomPreview(text), At: event.CreatedAt, SessionID: info.ID, Channel: info.Channel}
		}
	}
	return nil
}

// userMessageText returns the owner text of a user message, skipping the
// leading context blocks lana injected (REQ-LTC-001) and the per-attachment
// text blocks attach writes. Remaining attachments are summarized as a trailing
// "· N files" marker; a message that carries only attachments reads "N files".
func userMessageText(payload core.UserMessage) string {
	blocks := payload.Content
	if payload.ContextBlocks > 0 {
		if payload.ContextBlocks >= len(blocks) {
			blocks = nil
		} else {
			blocks = blocks[payload.ContextBlocks:]
		}
	}
	kept := make([]core.ContentBlock, 0, len(blocks))
	attachments := 0
	for _, block := range blocks {
		if block.Kind == core.BlockImage {
			attachments++
			continue
		}
		if block.Kind == core.BlockText && attach.IsBlockText(block.Text) {
			attachments++
			continue
		}
		kept = append(kept, block)
	}
	text := strings.TrimSpace(core.TextContent(kept))
	if attachments == 0 {
		return text
	}
	if text == "(attachments)" { // a files-only send stores this placeholder
		text = ""
	}
	label := fmt.Sprintf("%d files", attachments)
	if attachments == 1 {
		label = "1 file"
	}
	if text == "" {
		return label
	}
	return text + " · " + label
}

// roomPreview normalizes whitespace and cuts a preview to the room limit.
func roomPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	return toolfmt.Cut(text, roomPreviewLimit)
}

// roomWaiting maps every open approval or question to the rooms it marks
// waiting. A request belongs to the root session's agent, or to the child tag
// agent (REQ-ROOM-006).
func (s *Server) roomWaiting(ctx context.Context) map[string]presenceJSON {
	out := map[string]presenceJSON{}
	if s.approvals == nil && s.questions == nil {
		return out
	}
	requests := make([]openRequest, 0)
	if s.approvals != nil {
		requests = append(requests, s.approvals.openRequests()...)
	}
	if s.questions != nil {
		requests = append(requests, s.questions.openRequests()...)
	}
	if s.secretRequests != nil {
		requests = append(requests, s.secretRequests.openRequests()...)
	}
	for _, request := range requests {
		label := "Waiting for your answer"
		switch request.Kind {
		case "approval":
			label = "Waiting for your approval: " + request.Tool
		case "secret":
			label = "Waiting for a secret: " + request.Tool
		}
		presence := presenceJSON{
			State:     "waiting",
			Label:     cutLabel(label),
			Since:     request.Since,
			SessionID: request.SessionID,
		}
		for _, room := range s.openRequestRooms(ctx, request) {
			if room == "" {
				continue
			}
			if existing, ok := out[room]; !ok || presence.Since > existing.Since {
				out[room] = presence
			}
		}
	}
	return out
}

// openRequestRooms returns the room names an open request marks waiting.
func (s *Server) openRequestRooms(ctx context.Context, request openRequest) []string {
	rooms := make([]string, 0, 2)
	if request.Agent != "" {
		rooms = append(rooms, request.Agent)
	}
	root := sessionRoot(ctx, s.backend, request.SessionID)
	if root == "" {
		root = request.SessionID
	}
	if info, err := lookupSessionInfo(ctx, s.backend, root); err == nil {
		if core.IsChatHiddenChannel(info.Channel) {
			return nil
		}
		if root != request.SessionID && s.isTeamRoom(info.Agent) {
			return []string{info.Agent}
		}
		if info.Agent != "" {
			rooms = append(rooms, info.Agent)
		}
	}
	return rooms
}

// presenceFacts are the derived facts for one room. resolvePresence applies the
// precedence of REQ-ROOM-006.
type presenceFacts struct {
	waiting        bool
	waitingLabel   string
	waitingSince   int64
	waitingSession string

	working        bool
	workingLabel   string
	workingSince   int64
	workingSession string

	problem        bool
	problemLabel   string
	problemSince   int64
	problemSession string

	lastActiveAt int64
	now          int64
}

// resolvePresence is the pure presence function (REQ-ROOM-006, AC-ROOM-008,
// AC-ROOM-009, AC-ROOM-010).
func resolvePresence(f presenceFacts) presenceJSON {
	switch {
	case f.waiting:
		return presenceJSON{State: "waiting", Label: cutLabel(f.waitingLabel), Since: f.waitingSince, SessionID: f.waitingSession}
	case f.working:
		return presenceJSON{State: "working", Label: cutLabel(f.workingLabel), Since: f.workingSince, SessionID: f.workingSession}
	case f.problem:
		return presenceJSON{State: "problem", Label: cutLabel(f.problemLabel), Since: f.problemSince, SessionID: f.problemSession}
	}
	label := "No activity yet"
	if f.lastActiveAt > 0 {
		label = "Active " + relativeTime(f.now-f.lastActiveAt)
	}
	if f.lastActiveAt > 0 && f.now-f.lastActiveAt <= roomOnlineWindowMS {
		return presenceJSON{State: "online", Label: label, Since: f.lastActiveAt}
	}
	return presenceJSON{State: "resting", Label: label, Since: f.lastActiveAt}
}

// roomPresence gathers the facts of one room and resolves its presence.
func (s *Server) roomPresence(ctx context.Context, name string, summary roomSummary, waiting map[string]presenceJSON, now int64) presenceJSON {
	facts := presenceFacts{now: now}
	if p, ok := waiting[name]; ok {
		facts.waiting, facts.waitingLabel, facts.waitingSince, facts.waitingSession = true, p.Label, p.Since, p.SessionID
	}
	if label, since, sessionID, ok := s.roomWorking(ctx, name, summary); ok {
		facts.working, facts.workingLabel, facts.workingSince, facts.workingSession = true, label, since, sessionID
	}
	facts.lastActiveAt = summary.info.UpdatedAt
	if summary.failed {
		facts.problem, facts.problemLabel, facts.problemSince, facts.problemSession = true, summary.problem, summary.info.UpdatedAt, summary.info.ID
	}
	presence := resolvePresence(facts)
	presence.Project, presence.ProjectAgent, presence.ProjectSessionID = s.presenceProject(ctx, presence.SessionID)
	return presence
}

// presenceProject returns the project of the session named by a presence and
// the agent and id of its root session, reading the root session for a child.
// All three are empty when there is no root session or it has no project.
func (s *Server) presenceProject(ctx context.Context, sessionID string) (project, agent, rootID string) {
	if sessionID == "" {
		return "", "", ""
	}
	root := sessionRoot(ctx, s.backend, sessionID)
	info, err := lookupSessionInfo(ctx, s.backend, root)
	if err != nil || info.Project == "" {
		return "", "", ""
	}
	return info.Project, info.Agent, info.ID
}

// roomWorking reports the newest running session of an agent, including child
// sessions, with its label (REQ-ROOM-006).
func (s *Server) roomWorking(ctx context.Context, name string, summary roomSummary) (label string, since int64, sessionID string, ok bool) {
	sessions, err := s.backend.ListAgentSessions(ctx, core.SessionFilter{
		Agent: name, ExcludeChannels: core.ChatHiddenChannels(), Limit: roomWorkingScan,
	})
	if err != nil {
		s.logger.Debug("web: rooms working scan", "room", name, "error", err)
		return "", 0, "", false
	}
	// The agent's own chat wins over its work elsewhere: it runs in parallel
	// with a team room, and the row is the owner's chat with it.
	var elsewhere *core.SessionInfo
	for i, info := range sessions {
		if info.Status != SessionStatusRunning || !s.backend.TurnActive(info.ID) {
			continue
		}
		if info.ParentSessionID != "" {
			if elsewhere == nil {
				// Nested delegates may use a different channel from their root.
				root := sessionRoot(ctx, s.backend, info.ParentSessionID)
				if owner, err := lookupSessionInfo(ctx, s.backend, root); err == nil && (core.IsChatHiddenChannel(owner.Channel) || s.isTeamRoom(owner.Agent)) {
					continue
				}
				elsewhere = &sessions[i]
			}
			continue
		}
		if info == summary.info && summary.activity != "" {
			return summary.activity, summary.since, info.ID, true
		}
		label, since = s.roomRunningLabel(ctx, info)
		return label, since, info.ID, true
	}
	if elsewhere == nil {
		return "", 0, "", false
	}
	label, since = s.roomRunningLabel(ctx, *elsewhere)
	return label, since, elsewhere.ID, true
}

func (s *Server) isTeamRoom(name string) bool {
	room, ok := findRoom(s.backend, name)
	return ok && room.Kind == "team"
}

// Keep presence readable in the chat list, notification strip and header.
// The step details retain the original tool names.
func roomToolActivity(name string) string {
	switch strings.ToLower(name) {
	case "job_output":
		return "Checking task progress"
	case "job_list":
		return "Checking background tasks"
	case "job_kill":
		return "Stopping a background task"
	case "tool_search":
		return "Finding the right tool"
	case "bash", "terminal":
		return "Running a command"
	case "read_file":
		return "Reading files"
	case "glob", "grep":
		return "Searching files"
	case "write_file":
		return "Writing files"
	case "edit_file":
		return "Editing files"
	case "send_file":
		return "Sending a file"
	case "web_fetch":
		return "Reading a web page"
	case "web_search":
		return "Searching the web"
	case "task":
		return "Delegating a task"
	case "task_continue":
		return "Continuing a task"
	case "memory_read":
		return "Reading memory"
	case "memory_write":
		return "Updating memory"
	case "skill_load":
		return "Loading a skill"
	default:
		return "Working"
	}
}

// Only describe calls still pending in the current turn. Parallel calls
// can finish out of order, so match each result to its own call.
func (s *Server) roomRunningLabel(ctx context.Context, info core.SessionInfo) (string, int64) {
	page, err := s.backend.Events(ctx, info.ID, 0)
	if err != nil {
		return "Thinking", info.UpdatedAt
	}
	return runningLabel(info, page.Events)
}

func runningLabel(info core.SessionInfo, events []core.SessionEvent) (string, int64) {
	finished := make(map[string]bool)
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		switch event.Kind {
		case core.KindTurnStart, core.KindTurnEnd:
			return "Thinking", info.UpdatedAt
		case core.KindToolResult:
			var result struct {
				CallID string `json:"call_id"`
			}
			if json.Unmarshal(event.Payload, &result) == nil {
				finished[result.CallID] = true
			}
		case core.KindToolCall:
			var call core.ToolCallPayload
			if json.Unmarshal(event.Payload, &call) != nil || call.Name == "" || finished[call.CallID] {
				continue
			}
			since := event.CreatedAt
			if since <= 0 {
				since = info.UpdatedAt
			}
			return roomToolActivity(call.Name), since
		}
	}
	return "Thinking", info.UpdatedAt
}

// roomWebSession finds the current web session of a room or creates one. The
// second result is true when this call created the session (API-ROOM-003). A
// no-project session created at or before clearedAt is not reused, so the agent
// answers the next message with an empty context (REQ-ARC-006). A room clear
// only concerns the no-project sessions, so clearedAt is ignored for a project.
//
// project is the target project: "" is the no-project chat, the newest
// top-level web/owner session of the room whose project equals it, and a new
// session is created in that project when project is non-empty (spec 94).
func (s *Server) roomWebSession(ctx context.Context, backend Backend, room Agent, newTopic bool, clearedAt int64, project string) (string, bool, error) {
	if !newTopic {
		filter := core.SessionFilter{
			Agent:        room.Name,
			Channel:      "web",
			Address:      "owner",
			TopLevelOnly: true,
			Limit:        1,
		}
		if project == "" {
			filter.NoProject = true
		} else {
			filter.Project = project
		}
		sessions, err := backend.ListAgentSessions(ctx, filter)
		if err != nil {
			return "", false, err
		}
		if len(sessions) > 0 && (project != "" || clearedAt == 0 || sessions[0].CreatedAt > clearedAt) {
			return sessions[0].ID, false, nil
		}
	}
	if project != "" {
		creator, ok := backend.(ProjectSessionCreator)
		if !ok {
			return "", false, errProjectsUnavailable
		}
		session, err := creator.CreateProjectSession(ctx, room.Name, project)
		if err != nil {
			return "", false, err
		}
		return session.ID, true, nil
	}
	session, err := backend.CreateSession(ctx, room.Name, "")
	if err != nil {
		return "", false, err
	}
	return session.ID, true, nil
}

// writeProjectSendError answers the project errors of a send into a session
// (spec 94): 409 project_archived, folder_missing, not_in_project. It reports
// false when err is not one of them.
func writeProjectSendError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, ErrProjectArchived):
		writeAPIError(w, http.StatusConflict, "project_archived", "project is archived")
		return true
	case errors.Is(err, ErrFolderMissing):
		writeAPIError(w, http.StatusConflict, "folder_missing", "project folder is missing")
		return true
	case errors.Is(err, ErrNotInProject):
		writeAPIError(w, http.StatusConflict, "not_in_project", "agent is not in the project")
		return true
	}
	return false
}

// writeRoomProjectError answers the project errors of a project room send
// (spec 94). It reports false when err is not a project error.
func (s *Server) writeRoomProjectError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, errProjectsUnavailable):
		writeAPIError(w, http.StatusServiceUnavailable, "projects_unavailable", "projects are not available")
		return true
	case errors.Is(err, core.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "project_not_found", "project not found")
		return true
	}
	if writeProjectSendError(w, err) {
		return true
	}
	// The runtime also reports these as plain messages; map them the same way.
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "archived"):
		writeAPIError(w, http.StatusConflict, "project_archived", "project is archived")
		return true
	case strings.Contains(message, "folder missing"), strings.Contains(message, "folder not found"), strings.Contains(message, "folder_missing"):
		writeAPIError(w, http.StatusConflict, "folder_missing", "project folder is missing")
		return true
	case strings.Contains(message, "not in project"), strings.Contains(message, "not_in_project"):
		writeAPIError(w, http.StatusConflict, "not_in_project", "agent is not in the project")
		return true
	}
	return false
}

// roomMentionNote returns the runtime note for a team room whose text starts
// with a member mention, or "" (API-ROOM-003, AC-ROOM-013).
func roomMentionNote(room Agent, text string) string {
	// A group room routes @mentions itself; only a lead-mode team needs the
	// lead told to hand off.
	if room.Kind != "team" || room.Mode == core.TeamModeGroup {
		return ""
	}
	mention := mentionTarget(text)
	if mention == "" {
		return ""
	}
	for _, member := range room.Members {
		if strings.EqualFold(member, mention) {
			return "The owner addressed @" + member + ". Hand this request to " + member + " with the task tool and report back."
		}
	}
	return ""
}

// mentionTarget returns the token after a leading "@", or "".
func mentionTarget(text string) string {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") {
		return ""
	}
	rest := text[1:]
	if end := strings.IndexAny(rest, " \t\n"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// lockRoom returns the release of the per-room create lock (design
// §Concurrency).
func (s *Server) lockRoom(name string) func() {
	value, _ := s.roomLocks.LoadOrStore(name, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// sortRoomRows orders by last_active_at descending; rooms with no session last,
// by name (API-ROOM-001).
func sortRoomRows(rows []roomJSON) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch {
		case a.LastActiveAt > 0 && b.LastActiveAt > 0:
			if a.LastActiveAt != b.LastActiveAt {
				return a.LastActiveAt > b.LastActiveAt
			}
			return a.Name < b.Name
		case a.LastActiveAt > 0:
			return true
		case b.LastActiveAt > 0:
			return false
		default:
			return a.Name < b.Name
		}
	})
}

// parseSegmentQuery reads before and limit of API-ROOM-002.
func parseSegmentQuery(r *http.Request) (int, int64, error) {
	limit := defaultSegmentLimit
	query := r.URL.Query()
	if values, ok := query["limit"]; ok {
		parsed, err := strconv.Atoi(values[0])
		if err != nil || parsed < 1 || parsed > maxSegmentLimit {
			return 0, 0, errors.New("limit must be an integer between 1 and 20")
		}
		limit = parsed
	}
	var before int64
	if values, ok := query["before"]; ok {
		parsed, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || parsed < 0 {
			return 0, 0, errors.New("before must be a non-negative integer in milliseconds")
		}
		before = parsed
	}
	return limit, before, nil
}

// roomExists reports whether name is a configured agent or team.
func roomExists(backend Backend, name string) bool {
	if name == "" {
		return false
	}
	_, ok := findRoom(backend, name)
	return ok
}

// findRoom returns the agent or team row of a room name.
func findRoom(backend Backend, name string) (Agent, bool) {
	for _, agent := range backend.Agents() {
		if agent.Name == name {
			return agent, true
		}
	}
	return Agent{}, false
}

// cutLabel normalizes and cuts a presence label to the contract limit.
func cutLabel(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	return toolfmt.Cut(text, roomLabelLimit)
}

// relativeTime renders a coarse "12 min ago" style string.
func relativeTime(deltaMS int64) string {
	if deltaMS < 0 {
		deltaMS = 0
	}
	minutes := deltaMS / 60000
	switch {
	case minutes < 1:
		return "just now"
	case minutes < 60:
		return fmt.Sprintf("%d min ago", minutes)
	case minutes < 60*24:
		return fmt.Sprintf("%d h ago", minutes/60)
	default:
		return fmt.Sprintf("%d d ago", minutes/(60*24))
	}
}

// roomEvent is one SSE event the hub pushes to subscribers (API-ROOM-005).
type roomEvent struct {
	name string
	data []byte
}

// roomHub pushes changed room rows to every open stream. One goroutine runs
// while at least one subscriber is connected (REQ-ROOM-007).
type roomHub struct {
	s *Server

	refreshMu sync.Mutex // order initial snapshots and subsequent broadcasts
	mu        sync.Mutex
	cache     roomCache // entries protected by refreshMu
	changes   chan string
	subs      map[chan roomEvent]struct{}
	last      map[string]string
	interval  time.Duration
	running   bool
	stop      chan struct{}
}

func newRoomHub(s *Server) *roomHub {
	return &roomHub{
		s:        s,
		subs:     map[chan roomEvent]struct{}{},
		last:     map[string]string{},
		interval: defaultRoomTickInterval,
	}
}

// setInterval overrides the tick interval; it exists for tests.
func (h *roomHub) setInterval(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if d <= 0 {
		d = defaultRoomTickInterval
	}
	h.interval = d
}

// subscribe registers a stream and seeds the last-broadcast rows so the hub
// only pushes later changes. The first subscriber starts the goroutine
// (API-ROOM-005).
func (h *roomHub) subscribe(rows []roomJSON) (<-chan roomEvent, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running {
		h.last = make(map[string]string)
		for _, row := range rows {
			if data, err := json.Marshal(row); err == nil {
				h.last[row.Name] = string(data)
			}
		}
	}
	ch := make(chan roomEvent, roomSubscriberBuffer)
	h.subs[ch] = struct{}{}
	if !h.running {
		h.running = true
		h.stop = make(chan struct{})
		h.changes = make(chan string, 64)
		h.cache = make(roomCache)
		var sub *core.Subscription[core.SessionEvent]
		if src, ok := h.s.backend.(roomEventSource); ok {
			sub = src.SubscribeRoomEvents()
		}
		go h.loop(h.stop, h.changes, sub, h.interval, h.cache)
	}
	return ch, func() { h.unsubscribe(ch) }
}

// unsubscribe removes a stream and stops the goroutine after the last one
// leaves.
func (h *roomHub) unsubscribe(ch chan roomEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(ch)
}

func (h *roomHub) removeLocked(ch chan roomEvent) {
	delete(h.subs, ch)
	if len(h.subs) == 0 && h.running {
		h.running = false
		h.cache = nil
		h.last = make(map[string]string)
		h.changes = nil
		close(h.stop)
	}
}

// tick forces a full reconciliation.
func (h *roomHub) tick() { h.refresh(context.Background(), nil, nil, nil) }

func (h *roomHub) refresh(ctx context.Context, stop <-chan struct{}, selected map[string]bool, cache roomCache) {
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	rows, err := h.s.refreshRooms(ctx, selected, cache)
	if err != nil {
		h.s.logger.Warn("web: rooms stream", "error", err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running || (stop != nil && stop != h.stop) {
		return
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			continue
		}
		seen[row.Name] = true
		if string(data) == h.last[row.Name] {
			continue
		}
		h.last[row.Name] = string(data)
		h.sendLocked(roomEvent{name: "room", data: data})
		if !h.running {
			return
		}
	}
	if selected != nil {
		return
	}
	for key := range cache {
		if !seen[key.agent] {
			delete(cache, key)
		}
	}
	for name := range h.last {
		if !seen[name] {
			delete(h.last, name)
		}
	}
}

// sendLocked enqueues an event to every subscriber. A subscriber whose buffer
// is full is dropped and reconnects with a fresh rooms event (API-ROOM-005).
func (h *roomHub) sendLocked(event roomEvent) {
	for ch := range h.subs {
		select {
		case ch <- event:
		default:
			close(ch)
			h.removeLocked(ch)
		}
	}
}

// handleRoomsStream serves API-ROOM-005 (REQ-ROOM-007).
func (s *Server) handleRoomsStream(w http.ResponseWriter, r *http.Request) {
	if s.backend == nil {
		s.backendOrError(w)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.logger.Error("web: rooms stream: response writer cannot flush")
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	rows, events, unsubscribe, err := s.roomHub.open(r.Context())
	if err != nil {
		s.logger.Error("web: rooms stream", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")

	defer unsubscribe()

	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// A new subscriber first gets the full list (API-ROOM-005).
	if err := writeSSE(w, flusher, "rooms", "", roomsResponse{Rooms: rows}); err != nil {
		return
	}

	heartbeat := time.NewTicker(s.heartbeatInterval())
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopping():
			_ = writeSSE(w, flusher, "shutdown", "", struct{}{})
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case event, ok := <-events:
			if !ok {
				return
			}
			if err := writeSSE(w, flusher, event.name, "", json.RawMessage(event.data)); err != nil {
				return
			}
		}
	}
}

// SetRoomTickInterval overrides the room stream tick interval (tests).
func (s *Server) SetRoomTickInterval(d time.Duration) {
	if s.roomHub != nil {
		s.roomHub.setInterval(d)
	}
}
