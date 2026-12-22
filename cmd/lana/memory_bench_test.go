package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// BenchmarkMemoryHook runs the actual CLI against an explicit local corpus.
// Each cycle uses a separate OS process with the same throwaway LANA_HOME.
func BenchmarkMemoryHook(b *testing.B) {
	binary, dir, labels := os.Getenv("LANA_BENCH_BINARY"), os.Getenv("LANA_EVAL_NOTES"), os.Getenv("LANA_EVAL_QUERIES")
	if binary == "" || dir == "" || labels == "" {
		b.Skip("provide LANA_BENCH_BINARY, LANA_EVAL_NOTES and LANA_EVAL_QUERIES")
	}
	raw, err := os.ReadFile(labels)
	if err != nil {
		b.Fatal(err)
	}
	var prompts []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		_, q, ok := strings.Cut(line, "\t")
		if !ok || q == "" {
			b.Fatal("invalid query file")
		}
		prompts = append(prompts, q)
	}
	home, ws := b.TempDir(), b.TempDir()
	readers := []string{"codex", "claude", "agy"}
	if err := sharedmemory.Bind(home, ws, sharedmemory.Project{ID: "bench", Readers: readers}); err != nil {
		b.Fatal(err)
	}
	owner := sharedmemory.Client{Home: home, Workspace: ws, Reader: sharedmemory.Owner}
	if r, err := owner.Import(dir); err != nil || r.Imported == 0 {
		b.Fatalf("import failed (%+v, %v)", r, err)
	}
	for _, reader := range readers {
		b.Run(reader, func(b *testing.B) {
			samples := make([]time.Duration, 0, b.N)
			nonempty := 0
			for i := 0; i < b.N; i++ {
				query := prompts[i%len(prompts)]
				session := strconv.Itoa(b.N) + "-" + strconv.Itoa(i)
				event := map[string]any{"cwd": ws, "hook_event_name": "UserPromptSubmit", "prompt": query, "session_id": session}
				if reader == "agy" {
					event = map[string]any{"cwd": ws, "hookEventName": "PreInvocation", "invocationNum": 0, "lastUserInput": query, "conversationId": session}
				}
				input, err := json.Marshal(event)
				if err != nil {
					b.Fatal(err)
				}
				cmd := exec.Command(binary, "memory", "hook", reader)
				cmd.Stdin = strings.NewReader(string(input))
				cmd.Env = append(os.Environ(), "LANA_HOME="+home)
				start := time.Now()
				out, err := cmd.Output()
				samples = append(samples, time.Since(start))
				if err != nil || !json.Valid(out) {
					b.Fatalf("hook failed (%v)", err)
				}
				if strings.TrimSpace(string(out)) != "{}" {
					nonempty++
				}
			}
			slices.Sort(samples)
			b.ReportMetric(float64(nonempty), "replies")
			b.ReportMetric(float64(samples[(len(samples)-1)/2].Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(samples[(len(samples)*95-1)/100].Microseconds())/1000, "p95-ms")
			b.ReportMetric(float64(samples[len(samples)-1].Microseconds())/1000, "max-ms")
		})
	}
}
