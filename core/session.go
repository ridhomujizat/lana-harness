package core

import (
	"context"
	"encoding/json"
	"iter"
	"slices"
)

// Session channels that belong to a dedicated feature (Workflows, Tasks)
// rather than an agent's chat room or a project's Chats tab.
const (
	ChannelWorkflow      = "workflow"
	ChannelOrchestration = "orchestration"
)

var chatHiddenChannels = []string{ChannelWorkflow, ChannelOrchestration}

// ChatHiddenChannels returns the session channels excluded from chat rooms,
// room unread counts, and project chat lists. Sessions on these channels stay
// directly accessible by ID and included in usage statistics.
func ChatHiddenChannels() []string {
	return slices.Clone(chatHiddenChannels)
}

// IsChatHiddenChannel reports whether channel is excluded from chat rooms and
// project chat lists.
func IsChatHiddenChannel(channel string) bool {
	return slices.Contains(chatHiddenChannels, channel)
}

// SessionInfo is a projection of a session.
type SessionInfo struct {
	ID              string
	Agent           string
	Channel         string
	Address         string
	Workspace       string
	Project         string // "", or the id of the session's project (spec 94)
	Title           string
	TitleSource     string // "", auto, owner, or system: who set Title (spec 40)
	Status          string
	ParentSessionID string
	InheritedSeq    int64
	LastSeq         int64
	TurnCount       int64
	CreatedAt       int64
	UpdatedAt       int64
}

// NewSession is the input to Create.
type NewSession struct {
	Agent           string
	Channel         string
	Address         string
	Workspace       string
	Project         string // "", or the id of the session's project (spec 94)
	ParentSessionID string
	ParentCallID    string
	InheritedSeq    int64
	// Title and TitleSource set the session title at creation (spec 40,
	// REQ-TTL-007). Both are empty for a session the title pass names later.
	Title       string
	TitleSource string
}

// SessionFilter limits List.
type SessionFilter struct {
	Channel         string
	Address         string
	ParentSessionID string
	// Agent matches sessions.agent exactly; empty means no filter (REQ-ROOM-002).
	Agent string
	// Project matches sessions.project exactly when non-empty; empty means no
	// filter (spec 94).
	Project string
	// NoProject keeps only sessions with no project (spec 94).
	NoProject bool
	// ExcludeChannels leaves out sessions on these channels; empty means no
	// filter (REQ-ROOM-002).
	ExcludeChannels []string
	// TopLevelOnly excludes child sessions.
	TopLevelOnly bool
	// Before, when > 0, keeps only sessions last updated before this Unix ms
	// time (REQ-ROOM-002).
	Before int64
	// UpdatedAfter, when > 0, keeps only sessions last updated after this Unix
	// ms time. A cleared room passes its cleared_at so its timeline starts at
	// the clear (REQ-ARC-005).
	UpdatedAfter int64
	Limit        int
}

// SessionStore is the append-only event log.
type SessionStore interface {
	Create(ctx context.Context, s NewSession) (SessionInfo, error)
	Open(ctx context.Context, id string) (SessionInfo, error)
	Info(ctx context.Context, id string) (SessionInfo, error)
	Append(ctx context.Context, id string, drafts []EventDraft) ([]SessionEvent, error)
	Events(ctx context.Context, id string, fromSeq int64) iter.Seq2[SessionEvent, error]
	ChainEvents(ctx context.Context, id string) ([]SessionEvent, error)
	// ChainEventsAfter returns the ChainEvents entries with Seq > fromSeq and
	// the largest Seq over the full chain (0 when the chain is empty).
	ChainEventsAfter(ctx context.Context, id string, fromSeq int64) ([]SessionEvent, int64, error)
	DeriveMessages(ctx context.Context, id string) ([]Message, error)
	List(ctx context.Context, f SessionFilter) ([]SessionInfo, error)
	FindPrefix(ctx context.Context, prefix string) ([]SessionInfo, error)
	Fork(ctx context.Context, parentID string, atSeq int64) (SessionInfo, error)
	TryLease(ctx context.Context, id string) (release func() error, err error)
}

// LeaseProbe is an optional SessionStore extension. LeaseHolder reports the
// process holding the session lease without taking the lease.
type LeaseProbe interface {
	LeaseHolder(ctx context.Context, id string) (pid int, held bool, err error)
}

// SessionProjectSetter moves a session into a project (or out with "").
// The SQLite and in-memory stores implement it. It returns the existing
// session-not-found error for an unknown session.
type SessionProjectSetter interface {
	SetSessionProject(ctx context.Context, sessionID, project string) error
}

// SessionProjectBatchSetter moves multiple sessions into a project (or out
// with "") atomically. If any session does not exist, no session is updated
// and the session-not-found error is returned.
type SessionProjectBatchSetter interface {
	SetSessionsProject(ctx context.Context, sessionIDs []string, project string) error
}

// TurnEventReader is an optional SessionStore extension that reads only the
// events belonging to one turn of a session, avoiding a full session chain scan
// when only the latest turn is needed (such as background memory capture).
type TurnEventReader interface {
	TurnEvents(ctx context.Context, sessionID, turnID string) ([]SessionEvent, error)
}

// EventScanner is an optional SessionStore extension that reads events of the
// given kinds, across all sessions, created at or after sinceMS, in created_at
// order. It backs the monitoring dashboard scan (design.md §2, REQ-DSH-001).
type EventScanner interface {
	ScanEvents(ctx context.Context, kinds []string, sinceMS int64) iter.Seq2[ScannedEvent, error]
}

// AgentEventCounter is an optional SessionStore extension that counts the
// events of one agent's sessions (REQ-ROOM-002, REQ-ROOM-005). It backs the
// finished-turn count of a room. The SQLite store
// implements it; the in-memory store does not.
type AgentEventCounter interface {
	// CountAgentEvents counts the events of the given kinds in the sessions of
	// agent created after sinceMS. When topLevelOnly, only the agent's
	// top-level sessions are counted. An empty kinds slice returns 0 without
	// querying.
	CountAgentEvents(ctx context.Context, agent string, kinds []string, sinceMS int64, topLevelOnly bool) (int64, error)
}

// RoomUnreadCounter counts visible replies and questions independently of
// raw event totals. A model can log many assistant steps for one answer.
type RoomUnreadCounter interface {
	CountRoomUnread(ctx context.Context, agent string, sinceMS int64) (int64, error)
}

// RoomReadStore is an optional SessionStore extension that stores the last read
// time of every room (REQ-ROOM-005). The SQLite store implements it; the
// in-memory store does not.
type RoomReadStore interface {
	// RoomReadAt returns the last read time of room, or 0 when it was never
	// read.
	RoomReadAt(ctx context.Context, room string) (int64, error)
	// SetRoomRead stores at as the read time of room and returns the stored
	// value. The read time only moves forward.
	SetRoomRead(ctx context.Context, room string, at int64) (int64, error)
}

// RoomState is the read, archive, and clear state of one room (REQ-ARC-001).
// A zero time means never read, not archived, or never cleared.
type RoomState struct {
	ReadAt     int64
	ArchivedAt int64
	ClearedAt  int64
	// PinnedAt is when the room was pinned to the sidebar, 0 when it is not
	// (spec 100).
	PinnedAt int64
}

// RoomStateStore is an optional SessionStore extension that stores the archive
// and clear state of every room next to its read time (REQ-ARC-001). The SQLite
// store implements it; the in-memory store does not.
type RoomStateStore interface {
	// RoomStates returns every room's state keyed by room name (REQ-ARC-004).
	RoomStates(ctx context.Context) (map[string]RoomState, error)
	// SetRoomArchived stores at as the archive time of room, replacing any
	// previous value (REQ-ARC-002).
	SetRoomArchived(ctx context.Context, room string, at int64) error
	// SetRoomPinned stores at as the pin time of room, 0 to unpin it
	// (spec 100 REQ-PIN-003).
	SetRoomPinned(ctx context.Context, room string, at int64) error
	// SetRoomCleared stores at as the clear time of room and returns the
	// previous value (REQ-ARC-003).
	SetRoomCleared(ctx context.Context, room string, at int64) (previous int64, err error)
}

// ScannedEvent is one session_events row with the owning session's agent.
type ScannedEvent struct {
	SessionEvent
	Agent string // sessions.agent
}

// LiveFrame is a transient (streamed) frame that is not written to the log.
type LiveFrame struct {
	SessionID string
	Agent     string
	TurnID    string
	Kind      string
	Text      string
	CallID    string
	Name      string
	Input     json.RawMessage
	Status    string
	Output    string
	Queue     []string `json:"queue,omitempty"`
}

// AgentRegistry manages live agents and their inboxes.
type AgentRegistry interface {
	Send(ctx context.Context, sessionID string, text string) error
	Cancel(ctx context.Context, sessionID string) error
	SetAgent(ctx context.Context, sessionID string, agent string) error
	SetModel(ctx context.Context, sessionID string, model string) error
	SetReasoningEffort(ctx context.Context, sessionID string, effort string) error
	SubscribeLive(sessionID string) (*Subscription[LiveFrame], error)
}
