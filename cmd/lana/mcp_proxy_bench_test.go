package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Set LANA_BENCH_BINARY to an absolute path to measure the actual CLI process.
// Ready includes connect and the first list. Other cases reuse a live session.
func BenchmarkMCPProxy(b *testing.B) {
	exe, err := os.Executable()
	if err != nil {
		b.Fatal(err)
	}
	echo := newMCPEchoServer()
	remote := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return echo
	}, &sdk.StreamableHTTPOptions{Stateless: true}))
	defer remote.Close()
	home := b.TempDir()
	config := fmt.Sprintf(`[mcp.stdio]
command = %q
env = { LANA_MCP_TEST_SERVER = "1" }
[mcp.http]
url = %q
`, exe, remote.URL)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		b.Fatal(err)
	}

	for _, upstream := range []string{"stdio", "http"} {
		for _, route := range []string{"direct", "proxy"} {
			name := "echo"
			if route == "proxy" {
				name = "mcp__" + upstream + "__echo"
			}
			connect := func(b *testing.B) *sdk.ClientSession {
				var transport sdk.Transport
				switch {
				case route == "proxy":
					var cmd *exec.Cmd
					if binary := os.Getenv("LANA_BENCH_BINARY"); binary != "" {
						cmd = exec.Command(binary, "mcp", "proxy", upstream)
					} else {
						cmd = exec.Command(exe, "-test.run=^TestMCPProxyProcess$", "--", "mcp", "proxy", upstream)
						cmd.Env = append(os.Environ(), "LANA_TEST_PROXY=1")
					}
					cmd.Env = append(cmd.Environ(), "LANA_HOME="+home)
					cmd.Stderr = os.Stderr
					transport = &sdk.CommandTransport{Command: cmd}
				case upstream == "stdio":
					cmd := exec.Command(exe)
					cmd.Env = append(os.Environ(), "LANA_MCP_TEST_SERVER=1")
					transport = &sdk.CommandTransport{Command: cmd}
				default:
					transport = &sdk.StreamableClientTransport{Endpoint: remote.URL}
				}
				client := sdk.NewClient(&sdk.Implementation{Name: "bench", Version: "1"}, nil)
				ctx, cancel := context.WithTimeout(b.Context(), 5*time.Second)
				defer cancel()
				session, err := client.Connect(ctx, transport, nil)
				if err != nil {
					b.Fatal(err)
				}
				return session
			}
			list := func(b *testing.B, s *sdk.ClientSession) {
				ctx, cancel := context.WithTimeout(b.Context(), 5*time.Second)
				defer cancel()
				got, err := s.ListTools(ctx, nil)
				if err != nil || len(got.Tools) != 1 || got.Tools[0].Name != name {
					b.Fatalf("list: %+v, %v", got, err)
				}
			}
			prefix := upstream + "/" + route + "/"
			b.Run(prefix+"Ready", func(b *testing.B) {
				measureMCP(b, func() func() {
					s := connect(b)
					list(b, s)
					return func() { _ = s.Close() }
				})
			})
			for _, size := range []int{0, 32, 32768} {
				label := fmt.Sprintf("Call%d", size)
				if size == 0 {
					label = "List"
				}
				b.Run(prefix+label, func(b *testing.B) {
					s := connect(b)
					defer func() { _ = s.Close() }()
					list(b, s)
					text := strings.Repeat("x", size)
					args := map[string]string{"text": text}
					measureMCP(b, func() func() {
						if size == 0 {
							list(b, s)
							return nil
						}
						ctx, cancel := context.WithTimeout(b.Context(), 5*time.Second)
						defer cancel()
						result, err := s.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
						if err != nil || result.IsError || result.Content[0].(*sdk.TextContent).Text != text {
							b.Fatalf("unexpected echo response: %v", err)
						}
						return nil
					})
				})
			}
		}
	}
}

func measureMCP(b *testing.B, run func() func()) {
	samples := make([]time.Duration, b.N)
	b.ResetTimer()
	for i := range samples {
		start := time.Now()
		closeSession := run()
		samples[i] = time.Since(start)
		if closeSession != nil {
			b.StopTimer()
			closeSession()
			b.StartTimer()
		}
	}
	b.StopTimer()
	slices.Sort(samples)
	b.ReportMetric(float64(samples[len(samples)-1])/1e3, "max-us")
	for _, p := range []int{50, 95} {
		b.ReportMetric(float64(samples[(len(samples)*p-1)/100])/1e3, fmt.Sprintf("p%d-us", p))
	}
}
