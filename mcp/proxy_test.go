package mcp

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestProxyHandlerStripsConnectionMeta covers the proxy forwarding downstream
// connection metadata to an upstream that negotiated an older protocol
// version, which makes the upstream reject the call.
func TestProxyHandlerStripsConnectionMeta(t *testing.T) {
	const negotiated = "2025-06-18"

	var mu sync.Mutex
	var recordedMeta sdk.Meta
	upstream := sdk.NewServer(&sdk.Implementation{Name: "upstream", Version: "1"}, &sdk.ServerOptions{
		SupportedProtocolVersions: []string{negotiated},
	})
	upstream.AddTool(&sdk.Tool{
		Name:        "echo",
		Description: "Record and echo the metadata the upstream received.",
		InputSchema: objectSchema(),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		data, err := json.Marshal(req.Params.Meta)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		recordedMeta = maps.Clone(req.Params.Meta)
		mu.Unlock()
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(data)}}}, nil
	})

	ctx := context.Background()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	serverSession, err := upstream.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("connect upstream: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := sdk.NewClient(&sdk.Implementation{Name: "lana-proxy", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, &sdk.ClientSessionOptions{ProtocolVersion: negotiated})
	if err != nil {
		t.Fatalf("connect proxy session: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if got := session.InitializeResult().ProtocolVersion; got != negotiated {
		t.Fatalf("negotiated protocol version=%q want %q", got, negotiated)
	}

	meta := sdk.Meta{
		sdk.MetaKeyProtocolVersion:    "2026-07-28",
		sdk.MetaKeyClientInfo:         &sdk.Implementation{Name: "downstream-codex", Version: "9.9"},
		sdk.MetaKeyClientCapabilities: &sdk.ClientCapabilities{},
		"example.com/custom":          "kept",
	}
	before := maps.Clone(meta)
	req := &sdk.CallToolRequest{Params: &sdk.CallToolParamsRaw{
		Meta:      meta,
		Name:      "echo",
		Arguments: json.RawMessage(`{"text":"hi"}`),
	}}

	result, err := proxyHandler(session, "echo", 5*time.Second)(ctx, req)
	if err != nil {
		t.Fatalf("proxy call failed: %v", err)
	}
	if result == nil || result.IsError {
		t.Fatalf("proxy result=%+v", result)
	}
	if !reflect.DeepEqual(req.Params.Meta, before) {
		t.Fatalf("downstream meta mutated: got %v want %v", req.Params.Meta, before)
	}

	mu.Lock()
	gotMeta := maps.Clone(recordedMeta)
	mu.Unlock()
	if gotMeta["example.com/custom"] != "kept" {
		t.Fatalf("upstream meta=%v want custom key example.com/custom=kept", gotMeta)
	}
	if v, ok := gotMeta[sdk.MetaKeyProtocolVersion]; ok && v != negotiated {
		t.Fatalf("upstream protocolVersion=%v want %q (downstream version 2026-07-28 leaked)", v, negotiated)
	}
	if info, ok := gotMeta[sdk.MetaKeyClientInfo].(map[string]any); ok && info["name"] == "downstream-codex" {
		t.Fatalf("upstream received downstream clientInfo: %v", info)
	}

	if len(result.Content) == 0 {
		t.Fatal("upstream echo returned no content")
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("upstream echo content=%T want *sdk.TextContent", result.Content[0])
	}
	var echoed map[string]any
	if err := json.Unmarshal([]byte(text.Text), &echoed); err != nil {
		t.Fatalf("decode echoed meta %q: %v", text.Text, err)
	}
	if echoed["example.com/custom"] != "kept" {
		t.Fatalf("echoed meta=%v want custom key example.com/custom=kept", echoed)
	}
}

// TestProxyUpstreamMetaStripsConnectionKeys checks the metadata filter used by
// proxyHandler. Empty input returns nil, matching nil input.
func TestProxyUpstreamMetaStripsConnectionKeys(t *testing.T) {
	tests := []struct {
		name  string
		input sdk.Meta
		want  sdk.Meta
	}{
		{
			name: "strips all connection keys and keeps other meta",
			input: sdk.Meta{
				sdk.MetaKeyProtocolVersion:    "2026-07-28",
				sdk.MetaKeyClientInfo:         &sdk.Implementation{Name: "downstream-codex", Version: "9.9"},
				sdk.MetaKeyClientCapabilities: map[string]any{"sampling": map[string]any{}},
				sdk.MetaKeyLogLevel:           "debug", //nolint:staticcheck // per-connection log level key still sent by clients
				sdk.MetaKeySubscriptionID:     "sub-1",
				"progressToken":               "p-1",
				"example.com/custom":          "kept",
			},
			want: sdk.Meta{
				"progressToken":      "p-1",
				"example.com/custom": "kept",
			},
		},
		{
			name: "keeps custom keys unchanged",
			input: sdk.Meta{
				"example.com/custom": "kept",
				"progressToken":      "p-2",
			},
			want: sdk.Meta{
				"example.com/custom": "kept",
				"progressToken":      "p-2",
			},
		},
		{
			name:  "nil input",
			input: nil,
			want:  nil,
		},
		{
			name:  "empty input returns nil",
			input: sdk.Meta{},
			want:  nil,
		},
		{
			name: "does not mutate input",
			input: sdk.Meta{
				sdk.MetaKeyProtocolVersion: "2026-07-28",
				sdk.MetaKeyClientInfo:      &sdk.Implementation{Name: "downstream-codex", Version: "9.9"},
				"example.com/custom":       "kept",
			},
			want: sdk.Meta{"example.com/custom": "kept"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := maps.Clone(tc.input)
			got := upstreamMeta(tc.input)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("upstreamMeta()=%v want %v", got, tc.want)
			}
			if !reflect.DeepEqual(tc.input, before) {
				t.Fatalf("upstreamMeta mutated input: got %v want %v", tc.input, before)
			}
		})
	}
}
