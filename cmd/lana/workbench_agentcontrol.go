package main

import (
	"context"
	"fmt"

	"github.com/ridhomujizat/lana-harness/internal/agentcontrol"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
	"github.com/ridhomujizat/lana-harness/web"
)

// daemonAgentCore adapts the daemon's Workbench backend and the shared chat
// hubs to the agent control service. The web handlers and the service use the
// same core client and hubs (spec 101, T-003 LiveCore).
type daemonAgentCore struct {
	backend *workbenchBackend
	hubs    *livechat.Hubs
}

func newDaemonAgentCore(backend *workbenchBackend, server *web.Server, stop <-chan struct{}) (*daemonAgentCore, func()) {
	if server != nil {
		return &daemonAgentCore{backend: backend, hubs: server.ChatHubs()}, func() {}
	}
	hubs := livechat.NewHubs(
		func() livechat.Core { return backend },
		func() <-chan struct{} { return stop },
	)
	return &daemonAgentCore{backend: backend, hubs: hubs}, hubs.StopAll
}

// live returns a client to a running core. It never starts one.
func (c *daemonAgentCore) live(ctx context.Context) (*workbench.Client, func(), error) {
	c.backend.mu.Lock()
	client := c.backend.client
	c.backend.mu.Unlock()
	if client != nil {
		return client, func() {}, nil
	}
	client, err := workbench.Dial(ctx, c.backend.home)
	if err != nil {
		return nil, nil, agentcontrol.ErrCoreUnavailable
	}
	return client, func() { _ = client.Close() }, nil
}

func (c *daemonAgentCore) adapter(ctx context.Context) (*agentcontrol.LiveCore, func(), error) {
	client, done, err := c.live(ctx)
	if err != nil {
		return nil, nil, err
	}
	return agentcontrol.NewLiveCore(client, c.hubs), done, nil
}

// Create starts the core lazily, as the Workbench page does, so a Lana agent's
// first start works after a daemon start with no browser open.
func (c *daemonAgentCore) Create(ctx context.Context, opts workbench.CreateOptions) (workbench.Session, error) {
	client, err := c.backend.conn(ctx)
	if err != nil {
		return workbench.Session{}, fmt.Errorf("%w: %v", agentcontrol.ErrCoreUnavailable, err)
	}
	return agentcontrol.NewLiveCore(client, c.hubs).Create(ctx, opts)
}

func (c *daemonAgentCore) Get(ctx context.Context, id string) (workbench.Session, error) {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return workbench.Session{}, err
	}
	defer done()
	return adapter.Get(ctx, id)
}

func (c *daemonAgentCore) List(ctx context.Context) ([]workbench.Session, error) {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return adapter.List(ctx)
}

func (c *daemonAgentCore) Kill(ctx context.Context, id string) error {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return err
	}
	defer done()
	return adapter.Kill(ctx, id)
}

func (c *daemonAgentCore) Restart(ctx context.Context, id string) (workbench.Session, error) {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return workbench.Session{}, err
	}
	defer done()
	return adapter.Restart(ctx, id)
}

func (c *daemonAgentCore) Screen(ctx context.Context, sessionID string) (agentcontrol.PaneScreen, error) {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return agentcontrol.PaneScreen{}, err
	}
	defer done()
	return adapter.Screen(ctx, sessionID)
}

func (c *daemonAgentCore) Say(ctx context.Context, sessionID, text string) error {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return err
	}
	defer done()
	return adapter.Say(ctx, sessionID, text)
}

func (c *daemonAgentCore) Submit(ctx context.Context, sessionID string) error {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return err
	}
	defer done()
	return adapter.Submit(ctx, sessionID)
}

func (c *daemonAgentCore) WriteAnswer(ctx context.Context, sessionID, agent string, seqs [][]byte) error {
	adapter, done, err := c.adapter(ctx)
	if err != nil {
		return err
	}
	defer done()
	return adapter.WriteAnswer(ctx, sessionID, agent, seqs)
}

// Subscribe streams the core's session events for the notice watcher. It never
// starts a core.
func (c *daemonAgentCore) Subscribe(ctx context.Context) (<-chan workbench.Event, error) {
	client, done, err := c.live(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return client.Subscribe(ctx)
}
