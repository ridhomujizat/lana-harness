package agentcontrol

import (
	"context"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

// LiveCore adapts the Workbench client and the live chat hubs to the Core port
// the service uses. The runtime wiring installs it with the same client and
// hubs the web handlers use.
type LiveCore struct {
	Client *workbench.Client
	Hubs   *livechat.Hubs
}

// NewLiveCore builds the adapter over a client and hub registry.
func NewLiveCore(client *workbench.Client, hubs *livechat.Hubs) *LiveCore {
	return &LiveCore{Client: client, Hubs: hubs}
}

func (c *LiveCore) Create(ctx context.Context, opts workbench.CreateOptions) (workbench.Session, error) {
	if c == nil || c.Client == nil {
		return workbench.Session{}, ErrCoreUnavailable
	}
	return c.Client.Create(ctx, opts)
}

func (c *LiveCore) Get(ctx context.Context, id string) (workbench.Session, error) {
	if c == nil || c.Client == nil {
		return workbench.Session{}, ErrCoreUnavailable
	}
	return c.Client.Get(ctx, id)
}

func (c *LiveCore) List(ctx context.Context) ([]workbench.Session, error) {
	if c == nil || c.Client == nil {
		return nil, ErrCoreUnavailable
	}
	return c.Client.List(ctx)
}

func (c *LiveCore) Kill(ctx context.Context, id string) error {
	if c == nil || c.Client == nil {
		return ErrCoreUnavailable
	}
	return c.Client.Kill(ctx, id)
}

func (c *LiveCore) Restart(ctx context.Context, id string) (workbench.Session, error) {
	if c == nil || c.Client == nil {
		return workbench.Session{}, ErrCoreUnavailable
	}
	return c.Client.Restart(ctx, id)
}

// Subscribe streams the core's session events for the notice watch (T-006).
func (c *LiveCore) Subscribe(ctx context.Context) (<-chan workbench.Event, error) {
	if c == nil || c.Client == nil {
		return nil, ErrCoreUnavailable
	}
	return c.Client.Subscribe(ctx)
}

// screenReadTimeout bounds one screen read: the mirror wait and the wait for
// a fresh live update after the mirror is attached.
var screenReadTimeout = 2 * time.Second

// Screen reads the session and its live chat state: the input box, the
// spinner line and an open dialog. A failed or late read returns Stale=true so
// the caller does not take the missing dialog for an answered ask.
func (c *LiveCore) Screen(ctx context.Context, sessionID string) (PaneScreen, error) {
	if c == nil || c.Client == nil {
		return PaneScreen{}, ErrCoreUnavailable
	}
	sess, err := c.Client.Get(ctx, sessionID)
	if err != nil {
		return PaneScreen{}, err
	}
	screen := PaneScreen{State: sess.State, ConversationID: sess.ConversationID}
	if c.Hubs == nil {
		screen.Stale = true
		return screen, nil
	}
	hub := c.Hubs.Get(sessionID)
	hub.AddView()
	defer hub.RemoveView()
	mirror := hub.WaitMirror(screenReadTimeout)
	if mirror == nil {
		screen.Stale = true
		return screen, nil
	}
	since := time.Now()
	fresh, ok := hub.WaitScreenSince(since, screenReadTimeout)
	if !ok || fresh.Live == nil {
		screen.Stale = true
		return screen, nil
	}
	screen.Lines = mirror.Lines()
	screen.Command = fresh.Command
	screen.ToolName = fresh.ToolName
	screen.Path = fresh.Path
	screen.WorkingDir = fresh.WorkingDir
	screen.CutOff = fresh.CutOff
	screen.Draft = fresh.Draft
	screen.Status = fresh.Live.Status
	screen.InputEmpty = fresh.Live.InputEmpty
	screen.Dialog = fresh.Live.Dialog
	if fresh.Live.State != "" {
		screen.State = fresh.Live.State
	}
	screen.TranscriptMarker = hub.TranscriptMarker()
	screen.Ready = sess.Agent != "" && sess.State != "exited" && fresh.Live.Dialog == nil && fresh.Live.InputEmpty
	return screen, nil
}

// Say types one chat message into the pane through the shared say code.
func (c *LiveCore) Say(ctx context.Context, sessionID, text string) error {
	if c == nil || c.Hubs == nil {
		return ErrCoreUnavailable
	}
	hub := c.Hubs.Get(sessionID)
	return hub.Say(text, nil, false)
}

// Submit presses Enter alone in the pane.
func (c *LiveCore) Submit(ctx context.Context, sessionID string) error {
	if c == nil || c.Hubs == nil {
		return ErrCoreUnavailable
	}
	return c.Hubs.Get(sessionID).PressEnter()
}

// WriteAnswer opens a pending Codex question picker when needed and writes the
// answer key sequences with the adapter's key gap.
func (c *LiveCore) WriteAnswer(ctx context.Context, sessionID, agent string, seqs [][]byte) error {
	if c == nil || c.Hubs == nil {
		return ErrCoreUnavailable
	}
	hub := c.Hubs.Get(sessionID)
	livechat.OpenQuestion(agent, hub)
	return hub.WriteKeys(seqs)
}
