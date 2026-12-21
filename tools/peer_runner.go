package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

var allowedRemoteLocalTools = map[string]bool{
	"bash":       true,
	"read_file":  true,
	"write_file": true,
	"edit_file":  true,
	"glob":       true,
	"grep":       true,
}

// PeerRunner executes incoming remote tool calls on this laptop (API-MDV-046)
// and enforces this laptop's hardline floor with zero approval prompts
// (REQ-MDV-051). HardlineCheck is injected by cmd/lana (permission.MatchHardline)
// to avoid a tools -> tools/permission -> tools test import cycle.
type PeerRunner struct {
	Registry      *Registry
	Home          string
	SelfName      string
	UserHome      string
	HardlineCheck func(tool string, input json.RawMessage, workspace, home string) *core.HardlineMatch
}

// ListMCPTools returns all registered mcp__* tools on this laptop.
func (pr *PeerRunner) ListMCPTools(_ context.Context) ([]devices.RemoteToolSpec, error) {
	if pr.Registry == nil {
		return []devices.RemoteToolSpec{}, nil
	}
	var out []devices.RemoteToolSpec
	for _, name := range pr.Registry.Names() {
		if !strings.HasPrefix(name, "mcp__") {
			continue
		}
		t, ok := pr.Registry.Get(name)
		if !ok {
			continue
		}
		sp := t.Spec()
		out = append(out, devices.RemoteToolSpec{
			Name:        sp.Name,
			Description: sp.Description,
			InputSchema: sp.InputSchema,
		})
	}
	return out, nil
}

// CallTool checks the allowed tool set, runs the local hardline floor (any
// match refuses the call), executes the tool, and records an audit line.
func (pr *PeerRunner) CallTool(ctx context.Context, peerName string, req devices.RemoteToolRequest) (devices.RemoteToolResponse, error) {
	if !allowedRemoteLocalTools[req.Tool] && !strings.HasPrefix(req.Tool, "mcp__") {
		return devices.RemoteToolResponse{}, &devices.APIError{
			Status:  http.StatusNotFound,
			Code:    "unknown_tool",
			Message: "tool is not available for remote calls: " + req.Tool,
		}
	}
	if pr.Registry == nil {
		return devices.RemoteToolResponse{}, &devices.APIError{
			Status:  http.StatusNotFound,
			Code:    "unknown_tool",
			Message: "tool registry unavailable",
		}
	}
	tool, ok := pr.Registry.Get(req.Tool)
	if !ok {
		return devices.RemoteToolResponse{}, &devices.APIError{
			Status:  http.StatusNotFound,
			Code:    "unknown_tool",
			Message: "unknown tool: " + req.Tool,
		}
	}
	userHome := pr.UserHome
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}
	selfName := pr.SelfName
	if selfName == "" {
		selfName = "this laptop"
	}
	// Hardline floor (spec 95 REQ-MDV-051): any match (block or escalate) is
	// refused immediately because remote calls have no approval prompt.
	if pr.HardlineCheck != nil {
		if m := pr.HardlineCheck(req.Tool, req.Input, userHome, userHome); m != nil {
			msg := fmt.Sprintf("Refused on %s: %s (%s)", selfName, m.Reason, m.Rule)
			pr.audit(peerName, req.Caller.Agent, req.Tool, len(msg), "refused:"+m.Rule)
			return devices.RemoteToolResponse{
				Output:  msg,
				IsError: true,
				Refused: &devices.RefusalInfo{
					Rule:   m.Rule,
					Tier:   string(m.Tier),
					Reason: m.Reason,
				},
			}, nil
		}
	}

	start := time.Now()
	tc := core.ToolCtx{
		SessionID: fmt.Sprintf("peer:%s:%s", peerName, req.Caller.CallID),
		CallID:    req.Caller.CallID,
		AgentName: req.Caller.Agent,
		Workspace: userHome,
		Home:      pr.Home,
	}
	out, err := tool.Call(ctx, tc, req.Input)
	dur := time.Since(start).Milliseconds()
	if err != nil {
		pr.audit(peerName, req.Caller.Agent, req.Tool, len(err.Error()), "error")
		return devices.RemoteToolResponse{
			Output:     err.Error(),
			IsError:    true,
			DurationMS: dur,
		}, nil
	}
	isErr := out.Status != core.ToolStatusSuccess
	outcome := "ok"
	if isErr {
		outcome = string(out.Status)
	}
	pr.audit(peerName, req.Caller.Agent, req.Tool, len(out.Output), outcome)
	return devices.RemoteToolResponse{
		Output:     out.Output,
		IsError:    isErr,
		DurationMS: dur,
	}, nil
}

func (pr *PeerRunner) audit(peerName, agent, tool string, bytesOut int, outcome string) {
	if pr.Home == "" {
		return
	}
	_ = webfiles.AppendAudit(webfiles.AuditPath(pr.Home), webfiles.AuditEntry{
		Time:        time.Now().UnixMilli(),
		Kind:        "remote_tool_inbound",
		Target:      peerName + ":" + tool,
		ChangedKeys: []string{"agent=" + agent, fmt.Sprintf("bytes=%d", bytesOut), "outcome=" + outcome},
	})
}

// PeerKnowledgeAdapter adapts core.Knowledge to web.PeerKnowledge (API-MDV-048).
type PeerKnowledgeAdapter struct {
	Knowledge core.Knowledge
}

// Search searches local knowledge for a peer agent.
func (a *PeerKnowledgeAdapter) Search(ctx context.Context, query string, limit int) ([]devices.KnowledgeHit, error) {
	if a.Knowledge == nil {
		return []devices.KnowledgeHit{}, nil
	}
	if limit <= 0 {
		limit = 10
	}
	hits, err := a.Knowledge.Search(ctx, core.KnowledgeQuery{Text: query, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]devices.KnowledgeHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, devices.KnowledgeHit{
			Path:    h.Path,
			Title:   h.Title,
			Scope:   h.Scope,
			Snippet: h.Snippet,
		})
	}
	return out, nil
}

// Read returns one local knowledge page for a peer agent.
func (a *PeerKnowledgeAdapter) Read(ctx context.Context, path string) (devices.KnowledgePage, error) {
	if a.Knowledge == nil {
		return devices.KnowledgePage{}, os.ErrNotExist
	}
	doc, err := a.Knowledge.Read(ctx, path, 1, 2000)
	if err != nil {
		return devices.KnowledgePage{}, err
	}
	return devices.KnowledgePage{
		Path:  doc.Path,
		Title: doc.Title,
		Scope: doc.Scope,
		Body:  strings.Join(doc.Lines, "\n"),
	}, nil
}
