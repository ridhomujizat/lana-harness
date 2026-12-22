package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
	"github.com/ridhomujizat/lana-harness/tools"
)

func serveMemory(c sharedmemory.Client) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := sdk.NewServer(&sdk.Implementation{Name: "lana-memory", Version: version}, &sdk.ServerOptions{Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}}})
	project, err := c.Resolve()
	// Global registrations can start in unrelated projects. Never offer
	// memory tools there or infer another workspace from the model's input.
	if err != nil && !errors.Is(err, sharedmemory.ErrUnbound) {
		return err
	}
	if err == nil {
		for _, tool := range []tools.SharedMemoryTool{{}, {Write: true}} {
			if tool.Write && !project.CanWrite(c.Reader) {
				continue
			}
			spec := tool.Spec()
			def := &sdk.Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: !tool.Write}}
			server.AddTool(def, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				text, err := tool.Run(c, req.Params.Arguments)
				if err != nil {
					text = err.Error()
				}
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}, IsError: err != nil}, nil
			})
		}
	}
	if err := server.Run(ctx, &sdk.StdioTransport{}); ctx.Err() == nil {
		return err
	}
	return nil
}
