package codex

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

func buildBody(t *testing.T, req core.ChatRequest) map[string]any {
	t.Helper()
	data, err := buildRequestBody(req)
	if err != nil {
		t.Fatalf("buildRequestBody: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	return body
}

// REQ-CDX-004 / AC-CDX-002: the request has the instructions, the mapped
// input, the function tool, and the stream flags, and never temperature.
func TestBuildRequestBody(t *testing.T) {
	replay := reasoningPrefix + `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"thought"}],"encrypted_content":"enc"}`
	req := core.ChatRequest{
		Model:  "gpt-6.2-sol",
		System: "lana system prompt",
		Messages: []core.Message{
			{Role: core.RoleUser, Content: []core.ContentBlock{
				{Kind: core.BlockText, Text: "look"},
				{Kind: core.BlockImage, MediaType: "image/png", Data: []byte("png")},
			}},
			{Role: core.RoleAssistant, Content: []core.ContentBlock{
				{Kind: core.BlockThinking, Text: "thought", Signature: replay},
				{Kind: core.BlockThinking, Text: "foreign", Signature: "other-provider"},
				{Kind: core.BlockText, Text: "calling"},
				{Kind: core.BlockToolUse, ID: "call_1", Name: "read_file", Input: json.RawMessage(`{"path":"a.txt"}`)},
			}},
			{Role: core.RoleUser, Content: []core.ContentBlock{
				{Kind: core.BlockToolResult, ID: "call_1", Output: "done", Images: []core.ContentBlock{
					{Kind: core.BlockImage, MediaType: "image/jpeg", Data: []byte("img")},
				}},
			}},
		},
		Tools: []core.ToolSpec{{
			Name:        "read_file",
			Description: "read a file",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		}},
		MaxTokens:       1234,
		ReasoningEffort: "off",
		Temperature:     ptrFloat(0.7),
	}
	body := buildBody(t, req)

	if body["model"] != "gpt-6.2-sol" || body["instructions"] != "lana system prompt" {
		t.Fatalf("model/instructions = %v / %v", body["model"], body["instructions"])
	}
	cacheKey, _ := body["prompt_cache_key"].(string)
	if cacheKey == "" {
		t.Fatalf("prompt_cache_key missing: %v", body)
	}
	if cacheKey2, _ := buildBody(t, req)["prompt_cache_key"].(string); cacheKey != cacheKey2 {
		t.Fatalf("prompt_cache_key not deterministic: %q vs %q", cacheKey, cacheKey2)
	}
	// Loading a deferred tool mid-session must not churn prompt_cache_key.
	reqWithExtraTool := req
	reqWithExtraTool.Tools = append(append([]core.ToolSpec(nil), req.Tools...), core.ToolSpec{
		Name:        "calendar",
		Description: "Manage calendar events.",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	})
	if cacheKeyAfterLoad, _ := buildBody(t, reqWithExtraTool)["prompt_cache_key"].(string); cacheKeyAfterLoad != cacheKey {
		t.Fatalf("prompt_cache_key changed when deferred tool loaded: %q vs %q", cacheKeyAfterLoad, cacheKey)
	}
	if body["tool_choice"] != "auto" || body["parallel_tool_calls"] != true || body["store"] != false || body["stream"] != true {
		t.Fatalf("flags = %v", body)
	}
	if !reflect.DeepEqual(body["include"], []any{"reasoning.encrypted_content"}) {
		t.Fatalf("include = %v", body["include"])
	}
	if body["max_output_tokens"] != float64(1234) {
		t.Fatalf("max_output_tokens = %v", body["max_output_tokens"])
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("temperature was sent")
	}
	if _, ok := body["top_p"]; ok {
		t.Fatal("top_p was sent")
	}
	reasoning := body["reasoning"].(map[string]any)
	if reasoning["effort"] != "low" || reasoning["summary"] != "auto" {
		t.Fatalf("reasoning = %v", reasoning)
	}

	input := body["input"].([]any)
	if len(input) != 6 {
		t.Fatalf("input items = %d: %v", len(input), input)
	}
	user := input[0].(map[string]any)
	if user["type"] != "message" || user["role"] != "user" {
		t.Fatalf("user = %v", user)
	}
	parts := user["content"].([]any)
	if parts[0].(map[string]any)["type"] != "input_text" || parts[0].(map[string]any)["text"] != "look" {
		t.Fatalf("text part = %v", parts[0])
	}
	if parts[1].(map[string]any)["type"] != "input_image" ||
		parts[1].(map[string]any)["image_url"] != "data:image/png;base64,cG5n" {
		t.Fatalf("image part = %v", parts[1])
	}

	// The Codex reasoning item is replayed as it was stored; the foreign
	// thinking block is dropped.
	if !reflect.DeepEqual(input[1], map[string]any{
		"type": "reasoning", "id": "rs_1",
		"summary":           []any{map[string]any{"type": "summary_text", "text": "thought"}},
		"encrypted_content": "enc",
	}) {
		t.Fatalf("replayed reasoning = %v", input[1])
	}

	assistant := input[2].(map[string]any)
	if assistant["type"] != "message" || assistant["role"] != "assistant" {
		t.Fatalf("assistant = %v", assistant)
	}
	assistantParts := assistant["content"].([]any)
	if assistantParts[0].(map[string]any)["type"] != "output_text" || assistantParts[0].(map[string]any)["text"] != "calling" {
		t.Fatalf("assistant part = %v", assistantParts[0])
	}

	call := input[3].(map[string]any)
	if call["type"] != "function_call" || call["call_id"] != "call_1" || call["name"] != "read_file" ||
		call["arguments"] != `{"path":"a.txt"}` {
		t.Fatalf("function_call = %v", call)
	}
	output := input[4].(map[string]any)
	if output["type"] != "function_call_output" || output["call_id"] != "call_1" || output["output"] != "done" {
		t.Fatalf("function_call_output = %v", output)
	}
	toolImages := input[5].(map[string]any)
	if toolImages["type"] != "message" || toolImages["role"] != "user" {
		t.Fatalf("tool image message = %v", toolImages)
	}
	imageParts := toolImages["content"].([]any)
	if imageParts[0].(map[string]any)["image_url"] != "data:image/jpeg;base64,aW1n" {
		t.Fatalf("tool image = %v", imageParts[0])
	}

	tools := body["tools"].([]any)
	tool := tools[0].(map[string]any)
	if tool["type"] != "function" || tool["name"] != "read_file" || tool["description"] != "read a file" || tool["strict"] != false {
		t.Fatalf("tool = %v", tool)
	}
	if _, ok := tool["parameters"].(map[string]any); !ok {
		t.Fatalf("parameters = %v", tool["parameters"])
	}
}

// REQ-CDX-004: effort "off"/"none" sends the lowest level; other levels pass
// through; an empty effort sends no reasoning object.
func TestBuildRequestBodyEffort(t *testing.T) {
	cases := []struct {
		name     string
		model    string
		effort   string
		want     string
		wantNone bool
	}{
		{name: "default", model: "gpt-6.2-sol", effort: "", wantNone: true},
		{name: "off", model: "gpt-6.2-sol", effort: "off", want: "low"},
		{name: "none", model: "gpt-6.2-sol", effort: "none", want: "low"},
		{name: "high", model: "gpt-6.2-sol", effort: "high", want: "high"},
		{name: "xhigh", model: "gpt-6.2-sol", effort: "xhigh", want: "xhigh"},
		{name: "unknown model off", model: "nope", effort: "off", want: "low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := buildBody(t, core.ChatRequest{Model: tc.model, ReasoningEffort: tc.effort})
			reasoning, ok := body["reasoning"].(map[string]any)
			if tc.wantNone {
				if ok {
					t.Fatalf("reasoning = %v, want absent", reasoning)
				}
				return
			}
			if !ok || reasoning["effort"] != tc.want || reasoning["summary"] != "auto" {
				t.Fatalf("reasoning = %v, want effort %q", reasoning, tc.want)
			}
		})
	}
}

func ptrFloat(v float64) *float64 { return &v }
