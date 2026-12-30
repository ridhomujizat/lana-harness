package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/core"
)

// RunProxy serves one harness. Keep upstream sessions open until the harness
// disconnects. Bypass core.Tool so images, structured results and errors survive.
func RunProxy(ctx context.Context, servers map[string]core.MCPConfig, home, version string, transport sdk.Transport) error {
	manager := NewManager(servers, home, nil)
	defer func() { _ = manager.Close() }()

	proxy := sdk.NewServer(&sdk.Implementation{Name: "lana", Version: version}, &sdk.ServerOptions{
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
	})
	// Answer initialize immediately, even when a configured command is slow.
	var once sync.Once
	proxy.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/list" || method == "tools/call" {
				once.Do(func() { registerProxyTools(ctx, proxy, manager) })
			}
			return next(ctx, method, req)
		}
	})
	return proxy.Run(ctx, transport)
}

func registerProxyTools(ctx context.Context, proxy *sdk.Server, manager *Manager) {
	servers := manager.snapshotServers()
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Go(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if err := manager.connectLocked(ctx, s); err != nil {
				slog.Warn("mcp proxy: server unavailable", "server", s.name)
			}
		})
	}
	wg.Wait()

	// Sanitization and truncation can map distinct tools to the same name.
	// Never silently route an ambiguous name to one of them.
	count := make(map[string]int)
	for _, s := range servers {
		for _, t := range s.tools {
			if t != nil {
				count[toolName(s.name, t.Name)]++
			}
		}
	}
	for _, s := range servers {
		for _, t := range s.tools {
			if t == nil || t.Name == "" {
				continue
			}
			tool := *t
			tool.Name = toolName(s.name, t.Name)
			if count[tool.Name] > 1 {
				slog.Warn("mcp proxy: skipping ambiguous tool", "name", tool.Name)
				continue
			}
			addProxyTool(proxy, &tool, proxyHandler(s.session, t.Name, manager.CallTimeout))
		}
	}
}

// AddTool panics on invalid schemas. One malformed upstream tool must not
// take down the other servers.
func addProxyTool(proxy *sdk.Server, tool *sdk.Tool, handler sdk.ToolHandler) {
	defer func() {
		if recover() != nil {
			slog.Warn("mcp proxy: skipping invalid tool", "name", tool.Name)
		}
	}()
	proxy.AddTool(tool, handler)
}

// upstreamMeta copies downstream request meta without the per-connection keys,
// which belong to the downstream connection; the upstream session sets its own
// values for its negotiated protocol version.
func upstreamMeta(meta sdk.Meta) sdk.Meta {
	if len(meta) == 0 {
		return nil
	}
	copied := make(sdk.Meta, len(meta))
	for key, value := range meta {
		switch key {
		case sdk.MetaKeyProtocolVersion, sdk.MetaKeyClientInfo, sdk.MetaKeyClientCapabilities,
			sdk.MetaKeyLogLevel, sdk.MetaKeySubscriptionID: //nolint:staticcheck // per-connection log level key still sent by clients
			continue
		}
		copied[key] = value
	}
	return copied
}

func proxyHandler(session *sdk.ClientSession, name string, timeout time.Duration) sdk.ToolHandler {
	return func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		params := req.Params
		args := params.Arguments
		if len(args) == 0 {
			args = json.RawMessage("{}")
		}
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: name, Arguments: args, Meta: upstreamMeta(params.Meta),
			InputResponses: params.InputResponses, RequestState: params.RequestState,
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Transport errors can include credentials in upstream URLs.
			return nil, errors.New("upstream MCP call failed")
		}
		return result, nil
	}
}
