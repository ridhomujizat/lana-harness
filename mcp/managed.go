package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/core"
)

const (
	// managedRetry is how long a managed server that failed to connect stays
	// unavailable before the next try, so one outage does not slow every turn.
	managedRetry = time.Minute
	// managedDescription replaces maxDescription for a managed server: Google
	// documents the request format of update_doc in a 35 KB description. Tool
	// deferral (spec 65) keeps it out of a turn until the model loads it.
	managedDescription = 40 << 10
)

// Managed is an MCP server the runtime adds itself, next to the servers of the
// config file. Every agent gets its tools (spec 98).
type Managed struct {
	URL string
	// Client sends the requests and adds the authorization.
	Client *http.Client
	// Confirm answers one confirmation form of the server. An error declines
	// the action, and its text tells the model why.
	Confirm func(ctx context.Context, tc core.ToolCtx, form ConfirmForm) (choice string, err error)
	// Result may replace the text of a successful result. It returns false to
	// keep the default rendering.
	Result func(tc core.ToolCtx, tool, text string) (string, bool)
}

// ConfirmChoice is one answer of a confirmation form.
type ConfirmChoice struct{ Value, Label string }

// ConfirmForm is the form a server shows before it runs a sensitive action.
type ConfirmForm struct {
	Tool, Title, Message string
	Choices              []ConfirmChoice
}

// PutManaged adds a managed server or replaces it. It reports false when the
// config file already has a server with this name; that one is kept.
func (m *Manager) PutManaged(name string, managed Managed) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[name]; ok {
		if s.managed == nil {
			return false
		}
		// A call in flight keeps the session of the old entry.
		go m.dropServer(s)
	}
	m.servers[name] = &server{name: name, managed: &managed, state: stateStopped}
	return true
}

// RemoveManaged forgets a managed server. A config server is left alone.
func (m *Manager) RemoveManaged(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[name]; ok && s.managed != nil {
		delete(m.servers, name)
		go m.dropServer(s)
	}
}

func (m *Manager) dropServer(s *server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stopServer(s)
}

// ManagedServers returns the names of the managed servers, sorted.
func (m *Manager) ManagedServers() []string {
	var names []string
	for _, s := range m.snapshotServers() {
		if s.managed != nil {
			names = append(names, s.name)
		}
	}
	slices.Sort(names)
	return names
}

// WarmManaged connects the managed servers at the same time, so the first
// turn does not wait for them one by one.
func (m *Manager) WarmManaged(ctx context.Context) {
	var wg sync.WaitGroup
	for _, name := range m.ManagedServers() {
		wg.Go(func() { m.Ensure(ctx, []string{name}) })
	}
	wg.Wait()
}

func (m *Manager) managedTransport(managed *Managed) sdk.Transport {
	return &sdk.StreamableClientTransport{
		Endpoint: managed.URL, HTTPClient: managed.Client, DisableStandaloneSSE: true,
	}
}

// managedCall travels in the context of one tool call, so the form handler
// knows which call it answers.
type managedCall struct {
	tc    core.ToolCtx
	tool  string
	clock *callClock

	mu       sync.Mutex
	declined error
}

type managedCallKey struct{}

// clientOptions lets a managed server ask for confirmations.
func (s *server) clientOptions() *sdk.ClientOptions {
	if s.managed == nil {
		return nil
	}
	confirm := s.managed.Confirm
	return &sdk.ClientOptions{ElicitationHandler: func(ctx context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
		decline := &sdk.ElicitResult{Action: "decline"}
		call, _ := ctx.Value(managedCallKey{}).(*managedCall)
		if call == nil || confirm == nil {
			return decline, nil
		}
		field, form, ok := parseConfirmForm(req.Params)
		if !ok {
			call.decline(errors.New("the server asked something Lana cannot show"))
			return decline, nil
		}
		form.Tool = call.tool
		// The owner may take longer than the call timeout.
		call.clock.pause()
		defer call.clock.resume()
		choice, err := confirm(ctx, call.tc, form)
		if err != nil {
			call.decline(err)
			return decline, nil
		}
		if !slices.ContainsFunc(form.Choices, func(c ConfirmChoice) bool { return c.Value == choice }) {
			call.decline(errors.New("the answer is not one of the choices"))
			return decline, nil
		}
		return &sdk.ElicitResult{Action: "accept", Content: map[string]any{field: choice}}, nil
	}}
}

func (c *managedCall) decline(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.declined = err
}

func (c *managedCall) reason() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.declined
}

// parseConfirmForm reads a form with exactly one choice field, the shape of
// Google's confirmations. Anything else is refused rather than guessed.
func parseConfirmForm(params *sdk.ElicitParams) (field string, form ConfirmForm, ok bool) {
	if params == nil || (params.Mode != "" && params.Mode != "form") {
		return "", ConfirmForm{}, false
	}
	raw, err := json.Marshal(params.RequestedSchema)
	if err != nil {
		return "", ConfirmForm{}, false
	}
	var schema struct {
		Properties map[string]struct {
			Title     string   `json:"title"`
			Enum      []string `json:"enum"`
			EnumNames []string `json:"enumNames"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil || len(schema.Properties) != 1 {
		return "", ConfirmForm{}, false
	}
	for name, property := range schema.Properties {
		if len(property.Enum) < 2 {
			return "", ConfirmForm{}, false
		}
		field = name
		form.Title, form.Message = property.Title, params.Message
		for i, value := range property.Enum {
			label := value
			if i < len(property.EnumNames) && property.EnumNames[i] != "" {
				label = property.EnumNames[i]
			}
			form.Choices = append(form.Choices, ConfirmChoice{Value: value, Label: label})
		}
	}
	return field, form, true
}

var errCallTimeout = errors.New("tool call timed out")

// callClock bounds one tool call and stops counting while the owner answers.
type callClock struct {
	limit  time.Duration
	cancel context.CancelCauseFunc

	mu     sync.Mutex
	timer  *time.Timer
	paused int
	done   bool
}

func newCallClock(ctx context.Context, limit time.Duration) (context.Context, *callClock) {
	ctx, cancel := context.WithCancelCause(ctx)
	c := &callClock{limit: limit, cancel: cancel}
	c.timer = time.AfterFunc(limit, func() { cancel(errCallTimeout) })
	return ctx, c
}

func (c *callClock) pause() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paused++
	c.timer.Stop()
}

func (c *callClock) resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.paused--
	if c.paused == 0 && !c.done {
		c.timer.Reset(c.limit)
	}
}

func (c *callClock) stop() {
	c.mu.Lock()
	c.done = true
	c.timer.Stop()
	c.mu.Unlock()
	c.cancel(context.Canceled)
}

func logManagedUnavailable(s *server) {
	if s.managed != nil {
		slog.Warn("mcp: managed server unavailable", "server", s.name, "reason", s.reason)
	}
}
