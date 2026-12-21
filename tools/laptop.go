package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// LaptopToolNames lists the three remote tools registered only while at least
// one linked laptop is online and allows inbound calls (spec 95 REQ-MDV-001, 050).
var LaptopToolNames = []string{"laptop_bash", "laptop_files", "laptop_mcp"}

// LaptopSource supplies live peer state and RPC calls to the remote tools.
type LaptopSource interface {
	OnlineInbound() []devices.PeerState
	FindByName(name string) (devices.Peer, bool)
	Tools(ctx context.Context, peer devices.Peer) ([]devices.RemoteToolSpec, error)
	CallTool(ctx context.Context, peer devices.Peer, req devices.RemoteToolRequest) (devices.RemoteToolResponse, error)
	Subscribe() (<-chan devices.Event, func())
}

// LaptopTools registers and unregisters laptop_bash, laptop_files, and
// laptop_mcp as linked laptops come online/offline or use_linked changes.
type LaptopTools struct {
	reg       *Registry
	src       LaptopSource
	home      string
	selfName  string
	mu        sync.Mutex
	useLinked bool
	stop      context.CancelFunc
	wg        sync.WaitGroup
}

// NewLaptopTools creates a controller bound to reg and src.
func NewLaptopTools(reg *Registry, src LaptopSource, home, selfName string, useLinked bool) *LaptopTools {
	return &LaptopTools{
		reg:       reg,
		src:       src,
		home:      home,
		selfName:  selfName,
		useLinked: useLinked,
	}
}

// SetUseLinked toggles whether local agents receive remote tools.
func (lt *LaptopTools) SetUseLinked(on bool) {
	lt.mu.Lock()
	lt.useLinked = on
	lt.mu.Unlock()
	lt.Sync()
}

// Start reconciles the registry immediately and watches src events until ctx
// or Stop cancels it.
func (lt *LaptopTools) Start(ctx context.Context) {
	lt.Sync()
	if lt.src == nil {
		return
	}
	lctx, cancel := context.WithCancel(ctx)
	lt.mu.Lock()
	lt.stop = cancel
	lt.mu.Unlock()

	ch, unsub := lt.src.Subscribe()
	lt.wg.Add(1)
	go func() {
		defer lt.wg.Done()
		defer unsub()
		for {
			select {
			case <-lctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				switch ev.Type {
				case devices.EventStatus, devices.EventLinked, devices.EventUnlinked:
					lt.Sync()
				}
			}
		}
	}()
}

// Stop stops watching events.
func (lt *LaptopTools) Stop() {
	lt.mu.Lock()
	cancel := lt.stop
	lt.stop = nil
	lt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	lt.wg.Wait()
}

// Sync rebuilds or removes the three remote tools based on current online
// inbound laptops and use_linked (REQ-MDV-001, REQ-MDV-050).
func (lt *LaptopTools) Sync() {
	lt.mu.Lock()
	useLinked := lt.useLinked
	lt.mu.Unlock()

	for _, name := range LaptopToolNames {
		lt.reg.Unregister(name)
	}
	if !useLinked || lt.src == nil {
		return
	}
	peers := lt.src.OnlineInbound()
	if len(peers) == 0 {
		return
	}
	names := make([]string, 0, len(peers))
	for _, p := range peers {
		names = append(names, p.Name)
	}
	_ = lt.reg.Register(&laptopBashTool{lt: lt, laptops: names})
	_ = lt.reg.Register(&laptopFilesTool{lt: lt, laptops: names})
	_ = lt.reg.Register(&laptopMCPTool{lt: lt, laptops: names})
}

func (lt *LaptopTools) invoke(ctx context.Context, tc core.ToolCtx, laptop, remoteTool string, input json.RawMessage, timeoutS int) (core.ToolOutput, error) {
	if lt.src == nil {
		return core.ToolOutput{Status: core.ToolStatusError, Output: "linked laptops are not available", Meta: map[string]any{"laptop": laptop}}, nil
	}
	peer, ok := lt.src.FindByName(laptop)
	if !ok {
		return core.ToolOutput{Status: core.ToolStatusError, Output: fmt.Sprintf("%s is offline or not linked.", laptop), Meta: map[string]any{"laptop": laptop}}, nil
	}
	req := devices.RemoteToolRequest{
		Tool:     remoteTool,
		Input:    input,
		TimeoutS: timeoutS,
		Caller: devices.RemoteToolCaller{
			Laptop:    lt.selfName,
			Agent:     tc.AgentName,
			SessionID: tc.SessionID,
			CallID:    tc.CallID,
		},
	}
	resp, err := lt.src.CallTool(ctx, peer, req)
	outcome := "ok"
	var out core.ToolOutput
	switch {
	case errors.Is(err, devices.ErrLaptopOffline):
		outcome = "laptop_offline"
		out = core.ToolOutput{
			Status: core.ToolStatusError,
			Output: fmt.Sprintf("laptop_offline: %s went offline during %s. Do not retry automatically.", peer.Name, remoteTool),
			Meta:   map[string]any{"laptop": peer.Name},
		}
	case err != nil:
		outcome = "error"
		out = core.ToolOutput{
			Status: core.ToolStatusError,
			Output: fmt.Sprintf("Error on %s: %v", peer.Name, err),
			Meta:   map[string]any{"laptop": peer.Name},
		}
	case resp.Refused != nil:
		outcome = "refused:" + resp.Refused.Rule
		out = core.ToolOutput{
			Status: core.ToolStatusRejected,
			Output: resp.Output,
			Meta:   map[string]any{"laptop": peer.Name, "refused": resp.Refused},
		}
	case resp.IsError:
		outcome = "tool_error"
		out = core.ToolOutput{
			Status: core.ToolStatusError,
			Output: resp.Output,
			Meta:   map[string]any{"laptop": peer.Name},
		}
	default:
		out = core.ToolOutput{
			Status: core.ToolStatusSuccess,
			Output: resp.Output,
			Meta:   map[string]any{"laptop": peer.Name},
		}
	}
	if lt.home != "" {
		_ = webfiles.AppendAudit(webfiles.AuditPath(lt.home), webfiles.AuditEntry{
			Time:        time.Now().UnixMilli(),
			Kind:        "remote_tool",
			Target:      peer.Name + ":" + remoteTool,
			ChangedKeys: []string{"agent=" + tc.AgentName, "bytes=" + fmt.Sprintf("%d", len(out.Output)), "outcome=" + outcome},
		})
	}
	return out, nil
}

type laptopBashTool struct {
	lt      *LaptopTools
	laptops []string
}

func (t *laptopBashTool) Spec() core.ToolSpec {
	schema, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"laptop":    map[string]any{"type": "string", "enum": t.laptops, "description": "Linked laptop name."},
			"command":   map[string]any{"type": "string", "description": "Shell command to run on that laptop."},
			"cwd":       map[string]any{"type": "string", "description": "Optional working directory on that laptop."},
			"timeout_s": map[string]any{"type": "integer", "description": "Optional timeout in seconds."},
		},
		"required": []string{"laptop", "command"},
	})
	return core.ToolSpec{
		Name:        "laptop_bash",
		Description: "Run a terminal command on a linked online laptop (" + strings.Join(t.laptops, ", ") + "). No approval prompt; that laptop's hardline rules still apply.",
		InputSchema: schema,
	}
}

func (t *laptopBashTool) Risk(json.RawMessage) core.Risk { return core.RiskRemote }

func (t *laptopBashTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in struct {
		Laptop   string `json:"laptop"`
		Command  string `json:"command"`
		Cwd      string `json:"cwd,omitempty"`
		TimeoutS int    `json:"timeout_s,omitempty"`
	}
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	if strings.TrimSpace(in.Laptop) == "" || strings.TrimSpace(in.Command) == "" {
		return inputErrorOutput(errors.New("laptop and command are required"))
	}
	payload := map[string]any{"command": in.Command}
	if in.Cwd != "" {
		payload["cwd"] = in.Cwd
	}
	if in.TimeoutS > 0 {
		payload["timeout"] = in.TimeoutS
	}
	b, _ := json.Marshal(payload)
	return t.lt.invoke(ctx, tc, in.Laptop, "bash", b, in.TimeoutS)
}

type laptopFilesTool struct {
	lt      *LaptopTools
	laptops []string
}

func (t *laptopFilesTool) Spec() core.ToolSpec {
	schema, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"laptop":  map[string]any{"type": "string", "enum": t.laptops},
			"op":      map[string]any{"type": "string", "enum": []string{"read", "write", "edit", "glob", "grep"}},
			"path":    map[string]any{"type": "string"},
			"content": map[string]any{"type": "string"},
			"old":     map[string]any{"type": "string"},
			"new":     map[string]any{"type": "string"},
			"pattern": map[string]any{"type": "string"},
		},
		"required": []string{"laptop", "op"},
	})
	return core.ToolSpec{
		Name:        "laptop_files",
		Description: "Read, write, edit, glob, or grep files on a linked online laptop (" + strings.Join(t.laptops, ", ") + ").",
		InputSchema: schema,
	}
}

func (t *laptopFilesTool) Risk(json.RawMessage) core.Risk { return core.RiskRemote }

func (t *laptopFilesTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return inputErrorOutput(err)
	}
	laptop, _ := m["laptop"].(string)
	op, _ := m["op"].(string)
	var toolName string
	switch op {
	case "read":
		toolName = "read_file"
	case "write":
		toolName = "write_file"
	case "edit":
		toolName = "edit_file"
	case "glob":
		toolName = "glob"
	case "grep":
		toolName = "grep"
	default:
		return inputErrorOutput(errors.New("op must be read, write, edit, glob, or grep"))
	}
	if strings.TrimSpace(laptop) == "" {
		return inputErrorOutput(errors.New("laptop is required"))
	}
	delete(m, "laptop")
	delete(m, "op")
	b, _ := json.Marshal(m)
	return t.lt.invoke(ctx, tc, laptop, toolName, b, 0)
}

type laptopMCPTool struct {
	lt      *LaptopTools
	laptops []string
}

func (t *laptopMCPTool) Spec() core.ToolSpec {
	schema, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"laptop": map[string]any{"type": "string", "enum": t.laptops},
			"tool":   map[string]any{"type": "string", "description": "Remote MCP tool name (mcp__...)."},
			"input":  map[string]any{"type": "object", "description": "Arguments for the remote MCP tool."},
		},
		"required": []string{"laptop", "tool"},
	})
	return core.ToolSpec{
		Name:        "laptop_mcp",
		Description: "Call an MCP tool configured on a linked online laptop (" + strings.Join(t.laptops, ", ") + ").",
		InputSchema: schema,
	}
}

func (t *laptopMCPTool) Risk(json.RawMessage) core.Risk { return core.RiskRemote }

func (t *laptopMCPTool) Call(ctx context.Context, tc core.ToolCtx, raw json.RawMessage) (core.ToolOutput, error) {
	var in struct {
		Laptop string          `json:"laptop"`
		Tool   string          `json:"tool"`
		Input  json.RawMessage `json:"input"`
	}
	if err := decodeInput(raw, &in); err != nil {
		return inputErrorOutput(err)
	}
	if strings.TrimSpace(in.Laptop) == "" || !strings.HasPrefix(in.Tool, "mcp__") {
		return inputErrorOutput(errors.New("laptop and an mcp__ tool name are required"))
	}
	if len(in.Input) == 0 {
		in.Input = json.RawMessage("{}")
	}
	return t.lt.invoke(ctx, tc, in.Laptop, in.Tool, in.Input, 0)
}
